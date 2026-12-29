package deploy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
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

func copyStaticBuildMedia(ctx context.Context, driver storage.Driver, buildDir string) error {
	keys, err := scanStaticBuildMedia(buildDir)
	if err != nil {
		return err
	}
	missing := []string{}
	for _, key := range keys {
		err := copyStaticMediaFile(ctx, driver, key, filepath.Join(buildDir, "media", filepath.FromSlash(key)))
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
	return nil
}

func copyStaticMediaFile(ctx context.Context, driver storage.Driver, key, target string) error {
	r, err := driver.Open(ctx, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		_ = r.Close()
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".media-*")
	if err != nil {
		_ = r.Close()
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	_, copyErr := io.Copy(tmp, r)
	closeInErr := r.Close()
	closeOutErr := tmp.Close()
	if err := errors.Join(copyErr, closeInErr, closeOutErr); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

func scanStaticBuildMedia(buildDir string) ([]string, error) {
	found := map[string]bool{}
	err := filepath.WalkDir(buildDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !staticMediaTextExtensions[strings.ToLower(filepath.Ext(entry.Name()))] {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("scan static build media references: %w", err)
		}
		scanErr := scanStaticMediaKeys(file, found)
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

// scanStaticMediaKeys reads text once. A candidate ends where HTML, JSON,
// Markdown or CSS delimits an address; storage keys themselves carry none of
// those bytes.
func scanStaticMediaKeys(r io.Reader, found map[string]bool) error {
	const needle = "/media/"
	reader := bufio.NewReader(r)
	matched := 0
	candidate := make([]byte, 0, 256)
	inAddress := false
	for {
		b, err := reader.ReadByte()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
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
				candidate = candidate[:0]
				matched = 0
			}
			continue
		}
		if staticMediaDelimiter(b) || len(candidate) >= staticMediaAddressLimit {
			if key, ok := staticMediaKey("/media/" + string(candidate)); ok {
				found[key] = true
			}
			inAddress = false
			if b == '/' {
				matched = 1
			}
			continue
		}
		candidate = append(candidate, b)
	}
	if inAddress {
		if key, ok := staticMediaKey("/media/" + string(candidate)); ok {
			found[key] = true
		}
	}
	return nil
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
