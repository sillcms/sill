package deploy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"gocms/api/internal/storage"
)

var staticMediaTextExtensions = map[string]bool{
	".css": true, ".html": true, ".json": true, ".md": true, ".txt": true, ".xml": true,
}

func copyStaticBuildMedia(ctx context.Context, driver storage.Driver, buildDir string, origins []string) error {
	keys, err := scanStaticBuildMedia(ctx, buildDir, origins)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	missing := []string{}
	mediaDir := filepath.Join(buildDir, "media")
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := copyStaticMediaFile(ctx, driver, key, filepath.Join(mediaDir, filepath.FromSlash(key)), mediaDir)
		if errors.Is(err, storage.ErrNotFound) {
			missing = append(missing, key)
			continue
		}
		if err != nil {
			return fmt.Errorf("copy media upload %s: %w", key, err)
		}
	}
	if len(missing) > 0 {
		slog.WarnContext(ctx, "static build media missing", "event", "deploy.static_media_missing", "count", len(missing), "keys", missing)
	}
	return ctx.Err()
}

func copyStaticMediaFile(ctx context.Context, driver storage.Driver, key, target, mediaDir string) error {
	r, err := driver.Open(ctx, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		_ = r.Close()
		return err
	}
	for dir := filepath.Dir(target); ; dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, 0o755); err != nil {
			_ = r.Close()
			return err
		}
		if dir == mediaDir {
			break
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".media-*")
	if err != nil {
		_ = r.Close()
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	_, copyErr := io.Copy(tmp, &staticMediaContextReader{ctx: ctx, r: r})
	chmodErr := tmp.Chmod(0o644)
	closeInErr := r.Close()
	closeOutErr := tmp.Close()
	if err := errors.Join(copyErr, chmodErr, closeInErr, closeOutErr); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

type staticMediaContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *staticMediaContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func scanStaticBuildMedia(ctx context.Context, buildDir string, origins []string) ([]string, error) {
	found := map[string]bool{}
	err := filepath.WalkDir(buildDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || !staticMediaTextExtensions[strings.ToLower(filepath.Ext(entry.Name()))] {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("scan static build media references: %w", err)
		}
		scanErr := scanStaticMediaKeys(ctx, file, found, origins)
		closeErr := file.Close()
		if scanErr != nil {
			return fmt.Errorf("scan static build media references in %s: %w", path, scanErr)
		}
		if closeErr != nil {
			return fmt.Errorf("scan static build media references in %s: %w", path, closeErr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(found))
	for key := range found {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

const staticMediaAddressLimit = 4096

// staticMediaOrigins names the origins whose absolute /media/ addresses belong
// to this site, normalized the way the renderer's URL.origin writes them. The
// SITE_URL and CMS_MEDIA_URL fallbacks match astro.config.mjs.
func staticMediaOrigins(env []string, apiURL, rendererOrigin string) []string {
	site := staticEnvValue(env, "SITE_URL")
	if site == "" {
		site = "http://localhost:4321"
	}
	media := staticEnvValue(env, "CMS_MEDIA_URL")
	if media == "" {
		media = site
	}
	seen := map[string]bool{}
	origins := []string{}
	for _, raw := range []string{site, apiURL, rendererOrigin, media} {
		origin := staticMediaOrigin(raw)
		if origin != "" && !seen[origin] {
			seen[origin] = true
			origins = append(origins, origin)
		}
	}
	return origins
}

func staticEnvValue(env []string, name string) string {
	for _, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if ok && key == name {
			return value
		}
	}
	return ""
}

func staticMediaOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	// The renderer writes an international host name in its ASCII form.
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	port := u.Port()
	defaultPort := scheme == "http" && port == "80" || scheme == "https" && port == "443"
	if port != "" && !defaultPort {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// scanStaticMediaKeys reads text once as address tokens. A token ends at
// whitespace, quotes, parentheses, angle brackets, or an HTML quote entity;
// bytes such as = and , stay inside the token so a /media/ later in another
// address is not mistaken for an address of this site. A quote entity inside
// an address that a real quote or space opened belongs to that address.
func scanStaticMediaKeys(ctx context.Context, r io.Reader, found map[string]bool, origins []string) error {
	reader := bufio.NewReader(r)
	token := make([]byte, 0, 256)
	overlong := false
	// inEntityQuotes: the current attribute value or text writes its strings
	// with quote entities, as JSON in an attribute does.
	inEntityQuotes := false
	flush := func() {
		if len(token) > 0 && !overlong {
			if key, ok := staticMediaTokenKey(string(token), origins); ok {
				found[key] = true
			}
		}
		token = token[:0]
		overlong = false
	}
	add := func(b byte) {
		if len(token) < staticMediaAddressLimit {
			token = append(token, b)
		} else {
			overlong = true
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := reader.ReadByte()
		if errors.Is(err, io.EOF) {
			flush()
			return nil
		}
		if err != nil {
			return err
		}
		if b == '&' && staticMediaQuoteEntity(reader) {
			if !inEntityQuotes && staticMediaAddressBegins(string(token)) {
				add('"')
				continue
			}
			inEntityQuotes = true
			flush()
			continue
		}
		if staticMediaTokenDelimiter(b) {
			switch b {
			case '\'', '"', '<', '>':
				inEntityQuotes = false
			}
			flush()
			continue
		}
		add(b)
	}
}

func staticMediaAddressBegins(token string) bool {
	address := strings.ToLower(token[staticMediaAddressPrefix(token):])
	return strings.HasPrefix(address, "/") || strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://")
}

func staticMediaQuoteEntity(reader *bufio.Reader) bool {
	for _, tail := range []string{"quot;", "#34;", "#39;"} {
		peek, err := reader.Peek(len(tail))
		if err != nil || string(peek) != tail {
			continue
		}
		// Discard cannot fail after Peek filled the reader with these bytes.
		_, _ = reader.Discard(len(tail))
		return true
	}
	return false
}

func staticMediaTokenDelimiter(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r', '\'', '"', '(', ')', '<', '>':
		return true
	}
	return false
}

// staticMediaTokenKey returns the storage key for one address token. The only
// text allowed before the address is an unquoted HTML attribute name with = or
// a srcset descriptor with its comma.
func staticMediaTokenKey(token string, origins []string) (string, bool) {
	address := token
	if prefix := staticMediaAddressPrefix(token); prefix > 0 {
		address = token[prefix:]
	}
	// A srcset candidate without a descriptor ends in the list's comma.
	address = strings.TrimRight(address, ",")
	if address == "" {
		return "", false
	}
	u, err := url.Parse(address)
	if err == nil && u.Host != "" {
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return "", false
		}
		origin := staticMediaOrigin(address)
		own := false
		for _, candidate := range origins {
			if origin != "" && origin == candidate {
				own = true
				break
			}
		}
		if !own {
			return "", false
		}
		return staticMediaKey(u.EscapedPath())
	}
	if !strings.HasPrefix(address, "/media/") {
		return "", false
	}
	return staticMediaKey(address)
}

func staticMediaAddressPrefix(token string) int {
	if equals := strings.IndexByte(token, '='); equals > 0 && staticMediaAttributeName(token[:equals]) {
		return equals + 1
	}
	if strings.HasPrefix(token, ",") {
		return 1
	}
	if comma := strings.IndexByte(token, ','); comma > 0 && staticMediaSrcsetDescriptor(token[:comma]) {
		return comma + 1
	}
	return 0
}

func staticMediaAttributeName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		switch b {
		case '-', '_', ':', '.':
			continue
		}
		return false
	}
	return true
}

func staticMediaSrcsetDescriptor(descriptor string) bool {
	if len(descriptor) < 2 {
		return false
	}
	unit := descriptor[len(descriptor)-1]
	value := descriptor[:len(descriptor)-1]
	switch unit {
	case 'w':
		positive := false
		for i := 0; i < len(value); i++ {
			if value[i] < '0' || value[i] > '9' {
				return false
			}
			positive = positive || value[i] != '0'
		}
		return positive
	case 'x':
		digits := 0
		dots := 0
		positive := false
		for i := 0; i < len(value); i++ {
			switch {
			case value[i] >= '0' && value[i] <= '9':
				digits++
				positive = positive || value[i] != '0'
			case value[i] == '.':
				dots++
			default:
				return false
			}
		}
		return digits > 0 && dots <= 1 && positive
	}
	return false
}

// staticMediaKey decodes one address once and returns the storage key under
// /media/. Escapes that decode to separators are treated like the separators
// they produce, so a dot segment or an empty one is refused there.
func staticMediaKey(raw string) (string, bool) {
	path, _, _ := strings.Cut(raw, "?")
	path, _, _ = strings.Cut(path, "#")
	decoded, err := url.PathUnescape(path)
	if err != nil || !strings.HasPrefix(decoded, "/media/") {
		return "", false
	}
	key := strings.TrimPrefix(decoded, "/media/")
	if key == "" || strings.ContainsRune(key, '\\') || strings.ContainsFunc(key, unicode.IsControl) || !utf8.ValidString(key) {
		return "", false
	}
	if storage.HasPendingSegment(key) {
		return "", false
	}
	for _, segment := range strings.Split(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	return key, true
}
