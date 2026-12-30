package sitecache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
	"gocms/api/internal/slug"
)

var (
	errStaticUnavailable = errors.New("static site is not built")
	// errStaticNeedsSlash: the path names a page directory; live mode (Astro,
	// trailingSlash "always") redirects it to the path with a slash.
	errStaticNeedsSlash = errors.New("static page path needs a trailing slash")
)

type staticFiles struct {
	root string

	mu          sync.Mutex
	headersRoot string
	headers     buildHeaders
}

// buildHeaders is a build's _headers file: the site-wide "/*" block, which
// carries the AI usage policy and noindex, and the Content-Signal of each page
// whose entry overrides that policy, keyed by the file the page serves.
type buildHeaders struct {
	site    [][2]string
	signals map[string]string
}

// siteHeaders returns the build's headers. Parsed once per build, so serving a
// file costs no extra read.
func (s *staticFiles) siteHeaders(root string) buildHeaders {
	s.mu.Lock()
	defer s.mu.Unlock()
	if root == s.headersRoot {
		return s.headers
	}
	s.headersRoot, s.headers = root, parseSiteHeaders(filepath.Join(root, "_headers"))
	return s.headers
}

// headerPathRe matches safeHeaderPath in web/src/lib/aipolicy.ts: a page block
// names one page exactly. A pattern (`*`, `:name`) or any other path is
// ignored, so no block can reach a page it does not name.
var headerPathRe = regexp.MustCompile(`^/(?:(?:[A-Za-z0-9_-]|%[0-9A-F]{2})+/)*(?:(?:[A-Za-z0-9_-]|%[0-9A-F]{2})+\.md)?$`)

// headerPathFile returns the build file a page block's path serves. The path
// is percent-encoded, and no escape may decode to more than a file name's text.
func headerPathFile(path string) (string, bool) {
	if !headerPathRe.MatchString(path) {
		return "", false
	}
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, segment := range segments {
		name, err := url.PathUnescape(segment)
		if err != nil || !utf8.ValidString(name) || strings.ContainsAny(name, `/\%`) ||
			strings.ContainsFunc(name, unicode.IsControl) || name == "." || name == ".." {
			return "", false
		}
		segments[i] = name
	}
	rel := strings.Join(segments, "/")
	if rel == "" || strings.HasSuffix(rel, "/") {
		rel += "index.html"
	}
	return rel, true
}

func parseSiteHeaders(file string) buildHeaders {
	data, err := os.ReadFile(file)
	if err != nil {
		return buildHeaders{}
	}
	var out buildHeaders
	inSite := false
	page := ""
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			path := strings.TrimSpace(line)
			inSite = path == "/*"
			page, _ = headerPathFile(path)
			continue
		}
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch {
		case !ok || name == "":
		case inSite:
			out.site = append(out.site, [2]string{name, value})
		case page != "" && strings.EqualFold(name, "Content-Signal"):
			if out.signals == nil {
				out.signals = map[string]string{}
			}
			out.signals[page] = value
		}
	}
	return out
}

// forFile returns the headers for one served file: the site's, with the
// page's own Content-Signal when its entry overrides the site policy.
func (h buildHeaders) forFile(root, file string) [][2]string {
	if len(h.signals) == 0 {
		return h.site
	}
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return h.site
	}
	signal, ok := h.signals[filepath.ToSlash(rel)]
	if !ok {
		return h.site
	}
	out := make([][2]string, 0, len(h.site)+1)
	for _, header := range h.site {
		if !strings.EqualFold(header[0], "Content-Signal") {
			out = append(out, header)
		}
	}
	return append(out, [2]string{"Content-Signal", signal})
}

// applySiteHeaders matches web/src/middleware.ts in server mode: Content-Signal
// on HTML and Markdown only, every other site-wide header on every response.
func applySiteHeaders(c fiber.Ctx, headers [][2]string, contentType string) {
	page := strings.HasPrefix(contentType, "text/html") || strings.HasPrefix(contentType, "text/markdown")
	for _, h := range headers {
		if strings.EqualFold(h[0], "Content-Signal") && !page {
			continue
		}
		c.Set(h[0], h[1])
	}
}

func newStaticFiles(dir string) (*staticFiles, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &staticFiles{root: abs}, nil
}

// serve answers from the static build in root. When the build has nothing for the
// path, another spelling of a page it holds redirects there; otherwise missing
// (if set) answers instead of the 404 page.
func (s *staticFiles) serve(c fiber.Ctx, root, requestPath string, head bool, notFound NotFoundRecorder, missing func() error) error {
	file, err := s.resolve(root, c.OriginalURL())
	if errors.Is(err, errStaticNeedsSlash) {
		target := requestPath + "/"
		if q := string(c.Request().URI().QueryString()); q != "" {
			target += "?" + q
		}
		c.Set(fiber.HeaderLocation, target)
		return c.SendStatus(fiber.StatusMovedPermanently)
	}
	headers := s.siteHeaders(root)
	if err == nil {
		if strings.HasSuffix(requestPath, ".md") {
			c.Append(fiber.HeaderVary, "Accept")
			c.Append(fiber.HeaderLink, `<`+requestPath+`>; rel="alternate"; type="text/markdown"`)
		} else if mirror := markdownMirrorPath(requestPath); mirror != "" {
			if markdownFile := s.resolveCandidate(root, strings.TrimPrefix(mirror, "/")); markdownFile != "" {
				c.Append(fiber.HeaderVary, "Accept")
				c.Append(fiber.HeaderLink, `<`+mirror+`>; rel="alternate"; type="text/markdown"`)
				if prefersMarkdown(c.Get(fiber.HeaderAccept)) {
					file = markdownFile
				}
			}
		}
		data, readErr := os.ReadFile(file)
		if readErr == nil {
			return writeStaticFile(c, fiber.StatusOK, file, data, head, headers.forFile(root, file), strings.HasPrefix(requestPath, "/_astro/"))
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		if target := s.canonicalSpelling(root, c.OriginalURL()); target != "" {
			if q := string(c.Request().URI().QueryString()); q != "" {
				target += "?" + q
			}
			c.Set(fiber.HeaderLocation, target)
			return c.SendStatus(fiber.StatusMovedPermanently)
		}
	}
	if missing != nil {
		return missing()
	}
	recordStaticNotFound(notFound, notFoundHit(c, requestPath))
	if file := s.resolveCandidate(root, "404.html"); file != "" {
		if data, readErr := os.ReadFile(file); readErr == nil {
			return writeStaticFile(c, fiber.StatusNotFound, file, data, head, headers.site, false)
		}
	}
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	if head {
		return c.Status(fiber.StatusNotFound).Send(nil)
	}
	return c.Status(fiber.StatusNotFound).SendString("Not found\n")
}

func recordStaticNotFound(notFound NotFoundRecorder, hit redirects.NotFoundHit) {
	if notFound == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _ = notFound.RecordNotFound(ctx, hit)
	cancel()
}

// Files under /_astro/ carry a content hash in their names, including the
// images Astro converts during the build, so they never change.
func writeStaticFile(c fiber.Ctx, status int, file string, data []byte, head bool, headers [][2]string, hashed bool) error {
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	contentType := staticContentType(file, data)
	c.Set(fiber.HeaderContentType, contentType)
	if hashed {
		c.Set(fiber.HeaderCacheControl, "public, max-age=31536000, immutable")
	} else {
		c.Set(fiber.HeaderCacheControl, "public, max-age=60")
	}
	c.Set(fiber.HeaderETag, etag)
	applySiteHeaders(c, headers, contentType)
	if status == fiber.StatusOK && matchesETag(c.Get(fiber.HeaderIfNoneMatch), etag) {
		c.Response().Header.Del(fiber.HeaderContentLength)
		return c.SendStatus(fiber.StatusNotModified)
	}
	if head {
		return c.Status(status).Send(nil)
	}
	return c.Status(status).Send(data)
}

func staticContentType(file string, data []byte) string {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".json":
		return "application/json"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	case ".pdf":
		return "application/pdf"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	}
	if detected := mime.TypeByExtension(filepath.Ext(file)); detected != "" {
		return detected
	}
	if len(data) > 512 {
		data = data[:512]
	}
	return http.DetectContentType(data)
}

func (s *staticFiles) resolve(root, originalURL string) (string, error) {
	urlPath, ok := staticRequestPath(originalURL)
	if !ok {
		return "", os.ErrNotExist
	}
	rel := strings.Trim(urlPath, "/")
	// Lower-cased: on a case-insensitive filesystem /_Headers opens _headers.
	if buildOnlyFiles[strings.ToLower(rel)] {
		return "", os.ErrNotExist
	}
	if rel == "" || strings.HasSuffix(urlPath, "/") {
		if file := s.resolveCandidate(root, pathpkg.Join(rel, "index.html")); file != "" {
			return file, nil
		}
		return "", os.ErrNotExist
	}
	if file := s.resolveCandidate(root, rel); file != "" {
		return file, nil
	}
	if s.resolveCandidate(root, pathpkg.Join(rel, "index.html")) != "" {
		return "", errStaticNeedsSlash
	}
	return "", os.ErrNotExist
}

// canonicalSpelling returns the encoded canonical address of the page that
// originalURL, which no file answers, spells differently, or "" when the build
// has none.
func (s *staticFiles) canonicalSpelling(root, originalURL string) string {
	asked, ok := staticRequestPath(originalURL)
	// A target that starts "//" names another host.
	if !ok || strings.Contains(asked, "//") {
		return ""
	}
	segments := strings.Split(asked, "/")
	changed := false
	for i, segment := range segments {
		stem, ext := segment, ""
		if page, ok := strings.CutSuffix(segment, ".md"); ok && i == len(segments)-1 {
			stem, ext = page, ".md"
		}
		if canonical, err := slug.Canonical(stem); err == nil && canonical != stem {
			segments[i], changed = canonical+ext, true
		}
		segments[i] = slug.Encode(segments[i])
	}
	// An address that is already canonical would redirect to itself.
	if !changed {
		return ""
	}
	target := strings.Join(segments, "/")
	switch _, err := s.resolve(root, target); {
	case err == nil:
		return target
	case errors.Is(err, errStaticNeedsSlash):
		return target + "/"
	}
	return ""
}

// buildOnlyFiles are read by the front door itself; live mode does not serve them.
var buildOnlyFiles = map[string]bool{"_headers": true, "_redirects": true, "404.html": true}

func (s *staticFiles) built() bool {
	_, err := s.currentRoot()
	return err == nil
}

func (s *staticFiles) currentRoot() (string, error) {
	root, err := filepath.EvalSymlinks(filepath.Join(s.root, "current"))
	if err != nil {
		return "", errStaticUnavailable
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", errStaticUnavailable
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", errStaticUnavailable
	}
	return root, nil
}

func (s *staticFiles) resolveCandidate(root, rel string) string {
	if rel == "" || !staticSegmentsAllowed(rel) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return ""
	}
	inside, err := filepath.Rel(root, resolved)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return ""
	}
	if !staticSegmentsAllowed(filepath.ToSlash(inside)) {
		return ""
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return resolved
}

func staticRequestPath(originalURL string) (string, bool) {
	raw := strings.SplitN(originalURL, "?", 2)[0]
	if !strings.HasPrefix(raw, "/") {
		return "", false
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.ContainsRune(decoded, '\x00') || strings.ContainsRune(decoded, '\\') {
		return "", false
	}
	for i, segment := range strings.Split(decoded, "/") {
		if segment == ".." {
			return "", false
		}
		if strings.HasPrefix(segment, ".") && segment != "" && !(i == 1 && segment == ".well-known") {
			return "", false
		}
	}
	return decoded, true
}

// staticSegmentsAllowed rejects hidden path segments except the public
// .well-known prefix.
func staticSegmentsAllowed(rel string) bool {
	for i, segment := range strings.Split(rel, "/") {
		if segment == ".." {
			return false
		}
		if strings.HasPrefix(segment, ".") && segment != "" && !(i == 0 && segment == ".well-known") {
			return false
		}
	}
	return true
}
