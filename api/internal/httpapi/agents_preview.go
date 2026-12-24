package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/html"

	"gocms/api/internal/redirects"
)

const (
	previewJSONLD    = "jsonld"
	previewMarkdown  = "markdown"
	previewLLMs      = "llms"
	previewBodyLimit = 256 << 10
)

var previewParams = []string{"kind", "entry", "lang"}

// agentPreview is what the public site answered. Status 0 with Error set
// means the site could not be reached at all.
type agentPreview struct {
	Kind        string            `json:"kind"`
	Path        string            `json:"path"`
	Status      int               `json:"status"`
	Error       string            `json:"error,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Body        string            `json:"body,omitempty"`
	JSONLD      []json.RawMessage `json:"json_ld,omitempty"`
	Truncated   bool              `json:"truncated"`
}

func agentPreviewHandler(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Only the known parameters are read; one that names a URL, host or
		// path is refused rather than ignored, so a caller cannot think it took.
		for key := range c.Queries() {
			if !slices.Contains(previewParams, key) {
				return fiber.NewError(fiber.StatusBadRequest, "unknown parameter "+key+"; use kind, entry and lang")
			}
		}
		path, err := previewPath(c.Context(), d.Pool, c.Query("kind"), c.Query("entry"), c.Query("lang"))
		if err != nil {
			return err
		}
		target, err := previewURL(d.SiteURL, path)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fetchPreview(c.Context(), c.Query("kind"), path, target))
	}
}

// previewPath returns the public path to fetch. It comes only from the
// entry's stored type, slug, language and place as homepage, or the fixed /llms.txt.
func previewPath(ctx context.Context, pool *pgxpool.Pool, kind, entry, lang string) (string, error) {
	switch kind {
	case previewJSONLD, previewMarkdown:
		if lang != "" {
			return "", fiber.NewError(fiber.StatusBadRequest, "lang is only used with kind=llms")
		}
	case previewLLMs:
		if entry != "" {
			return "", fiber.NewError(fiber.StatusBadRequest, "entry is not used with kind=llms")
		}
	default:
		return "", fiber.NewError(fiber.StatusBadRequest, "kind must be jsonld, markdown or llms")
	}
	langs, err := redirects.ActiveLanguages(ctx, pool)
	if err != nil {
		return "", fmt.Errorf("load languages: %w", err)
	}
	if kind == previewLLMs {
		// The site serves one llms.txt with a section per language, so every
		// active language previews the same file.
		if lang != "" && !slices.ContainsFunc(langs, func(l redirects.Language) bool { return l.Code == lang }) {
			return "", fiber.NewError(fiber.StatusNotFound, "language not found or not active")
		}
		return "/llms.txt", nil
	}
	id, err := uuid.Parse(entry)
	if err != nil {
		return "", fiber.NewError(fiber.StatusBadRequest, "entry must be an entry id")
	}
	var ref redirects.EntryRef
	var status string
	err = pool.QueryRow(ctx, `SELECT type, slug, lang, status, `+redirects.IsHomepage+` FROM entries WHERE id = $1`, id).
		Scan(&ref.Type, &ref.Slug, &ref.Lang, &status, &ref.Homepage)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fiber.NewError(fiber.StatusNotFound, "entry not found")
	}
	if err != nil {
		return "", fmt.Errorf("load entry %s: %w", id, err)
	}
	if status != "published" {
		return "", fiber.NewError(fiber.StatusUnprocessableEntity, "entry is not published")
	}
	if !slices.ContainsFunc(langs, func(l redirects.Language) bool { return l.Code == ref.Lang }) {
		return "", fiber.NewError(fiber.StatusUnprocessableEntity, "entry's language is not active")
	}
	path := redirects.EntryPath(ref, langs)
	if path == "" {
		return "", fiber.NewError(fiber.StatusUnprocessableEntity, "entry has no page: its content type has no URL pattern")
	}
	if kind == previewMarkdown {
		path = redirects.MarkdownMirrorPath(path)
		if path == "" {
			return "", fiber.NewError(fiber.StatusUnprocessableEntity, "entry has no Markdown copy")
		}
	}
	return path, nil
}

// previewURL puts path under SITE_URL. The path is set as a path, never
// parsed as a URL, so a slug or prefix holding "//", "@" or "?" stays on the
// site's host. The base path keeps its escaping, so a "%2F" in SITE_URL is
// sent as "%2F". A path with a "." or ".." segment, encoded or not, is
// refused: a client or proxy would resolve it out from under SITE_URL's base.
func previewURL(siteURL, path string) (string, error) {
	site, err := url.Parse(strings.TrimRight(siteURL, "/"))
	if siteURL == "" || err != nil || site.Host == "" || (site.Scheme != "http" && site.Scheme != "https") {
		// The raw value may carry credentials, so it is neither returned nor logged.
		return "", fiber.NewError(fiber.StatusConflict, "SITE_URL is not set to an http(s) address")
	}
	u := url.URL{
		Scheme:  site.Scheme,
		User:    site.User,
		Host:    site.Host,
		Path:    site.Path + path,
		RawPath: site.EscapedPath() + (&url.URL{Path: path}).EscapedPath(),
	}
	if hasDotSegment(u.Path) {
		return "", fiber.NewError(fiber.StatusUnprocessableEntity, "the public path has a dot segment")
	}
	return u.String(), nil
}

// hasDotSegment reports a "." or ".." segment in a decoded path, whether it
// was split by "/" or by a backslash some servers treat the same way.
func hasDotSegment(decoded string) bool {
	for _, seg := range strings.FieldsFunc(decoded, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// jsonLDBlocks returns the valid JSON bodies of the <script> elements whose
// type attribute is application/ld+json. It tokenizes the page, so a ">" in
// another attribute, a data-type decoy or a script in a comment does not count,
// and a script without its </script> end tag is left out.
func jsonLDBlocks(page []byte) []json.RawMessage {
	var blocks []json.RawMessage
	z := html.NewTokenizer(bytes.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return blocks
		case html.StartTagToken:
			name, hasAttr := z.TagName()
			if string(name) != "script" || !hasAttr || !isJSONLDScript(z) {
				continue
			}
			var text strings.Builder
			tt := z.Next()
			for ; tt == html.TextToken; tt = z.Next() {
				text.Write(z.Text())
			}
			// A script the body cap cut off ends at EOF, not </script>; its
			// text may be a valid JSON prefix of a different value, so skip it.
			if tt != html.EndTagToken {
				continue
			}
			if block := json.RawMessage(strings.TrimSpace(text.String())); json.Valid(block) {
				blocks = append(blocks, block)
			}
		}
	}
}

// isJSONLDScript reads the attributes of the tag the tokenizer just returned;
// like a browser, it uses the first type attribute.
func isJSONLDScript(z *html.Tokenizer) bool {
	for {
		key, val, more := z.TagAttr()
		if string(key) == "type" {
			return strings.EqualFold(strings.TrimSpace(string(val)), "application/ld+json")
		}
		if !more {
			return false
		}
	}
}

func fetchPreview(ctx context.Context, kind, path, target string) agentPreview {
	out := agentPreview{Kind: kind, Path: path}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		out.Error = reachError
		return out
	}
	res, err := reachClient.Do(req)
	if err != nil {
		out.Error = reachErrState(err)
		return out
	}
	defer func() { _ = res.Body.Close() }()
	out.Status = res.StatusCode
	out.ContentType = res.Header.Get("Content-Type")
	body, err := io.ReadAll(io.LimitReader(res.Body, previewBodyLimit+1))
	if err != nil {
		// A read that fails part way (a timeout, a dropped connection) leaves
		// a partial body, which must not look like the whole file.
		out.Error = reachErrState(err)
		out.Truncated = true
	}
	if len(body) > previewBodyLimit {
		body = body[:previewBodyLimit]
		out.Truncated = true
	}
	if kind != previewJSONLD {
		text := strings.ToValidUTF8(string(body), "\uFFFD")
		if len(text) > previewBodyLimit {
			// Replacing a split character can grow the text past the cap.
			cut := previewBodyLimit
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut]
			out.Truncated = true
		}
		out.Body = text
		return out
	}
	out.JSONLD = jsonLDBlocks(body)
	return out
}
