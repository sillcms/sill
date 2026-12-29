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
	port := u.Port()
	defaultPort := scheme == "http" && port == "80" || scheme == "https" && port == "443"
	if port != "" && !defaultPort {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// scanStaticMediaKeys reads text once. A candidate ends where HTML, JSON,
// Markdown or CSS delimits an address; storage keys themselves carry none of
// those bytes.
func scanStaticMediaKeys(ctx context.Context, r io.Reader, found map[string]bool, origins []string) error {
	const needle = "/media/"
	maxOrigin := 0
	for _, origin := range origins {
		maxOrigin = max(maxOrigin, len(origin))
	}
	history := newStaticMediaWindow(maxOrigin + len(needle) + 1)
	reader := bufio.NewReader(r)
	matched := 0
	candidate := make([]byte, 0, 256)
	inAddress := false
	copyCandidate := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := reader.ReadByte()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		history.add(b)
		if !inAddress {
			if b == needle[matched] {
				matched++
			} else {
				matched = 0
				if b == '/' {
					matched = 1
				}
			}
			if matched == len(needle) {
				inAddress = true
				copyCandidate = staticMediaAddressStart(history.before(len(needle)), origins)
				candidate = candidate[:0]
				matched = 0
			}
			continue
		}
		if staticMediaDelimiter(b) || len(candidate) >= staticMediaAddressLimit {
			if copyCandidate {
				if key, ok := staticMediaKey("/media/" + string(candidate)); ok {
					found[key] = true
				}
			}
			inAddress = false
			copyCandidate = false
			matched = 0
			if b == '/' {
				matched = 1
			}
			continue
		}
		candidate = append(candidate, b)
	}
	if inAddress && copyCandidate {
		if key, ok := staticMediaKey("/media/" + string(candidate)); ok {
			found[key] = true
		}
	}
	return nil
}

type staticMediaWindow struct {
	buf   []byte
	start int
	len   int
}

func newStaticMediaWindow(capacity int) *staticMediaWindow {
	return &staticMediaWindow{buf: make([]byte, capacity)}
}

func (w *staticMediaWindow) add(b byte) {
	if w.len < len(w.buf) {
		w.buf[(w.start+w.len)%len(w.buf)] = b
		w.len++
		return
	}
	w.buf[w.start] = b
	w.start = (w.start + 1) % len(w.buf)
}

func (w *staticMediaWindow) before(drop int) []byte {
	length := w.len - drop
	if length < 0 {
		length = 0
	}
	out := make([]byte, length)
	for i := range out {
		out[i] = w.buf[(w.start+i)%len(w.buf)]
	}
	return out
}

// staticMediaAddressStart reports whether the bytes before /media/ start a
// root-relative URL where the formats scanned here write one, or end at one of
// the site's own origins.
func staticMediaAddressStart(prefix []byte, origins []string) bool {
	if len(prefix) == 0 || staticMediaAddressStartByte(prefix[len(prefix)-1]) {
		return true
	}
	for _, origin := range origins {
		if len(origin) == 0 || len(prefix) < len(origin) || string(prefix[len(prefix)-len(origin):]) != origin {
			continue
		}
		before := len(prefix) - len(origin)
		if before == 0 || staticMediaAddressStartByte(prefix[before-1]) {
			return true
		}
	}
	return false
}

func staticMediaAddressStartByte(b byte) bool {
	return b <= ' ' || b == '\'' || b == '"' || b == '(' || b == ',' || b == '=' || b == '>'
}

func staticMediaDelimiter(b byte) bool {
	if b <= ' ' || b == 0x7f {
		return true
	}
	switch b {
	case '\'', '"', '<', '>', '`', '\\', '(', ')', '[', ']', '{', '}', ',', ';':
		return true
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
	for _, segment := range strings.Split(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	return key, true
}
