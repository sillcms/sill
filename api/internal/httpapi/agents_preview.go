package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/redirects"
)

const (
	previewJSONLD    = "jsonld"
	previewMarkdown  = "markdown"
	previewLLMs      = "llms"
	previewBodyLimit = 256 << 10
)

var previewParams = []string{"kind", "entry", "lang"}

var jsonLDScript = regexp.MustCompile(`(?is)<script\b[^>]*\btype\s*=\s*["']?application/ld\+json["']?[^>]*>(.*?)</script\s*>`)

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
// entry's stored type, slug and language, or the fixed /llms.txt.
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
	err = pool.QueryRow(ctx, `SELECT type, slug, lang, status FROM entries WHERE id = $1`, id).Scan(&ref.Type, &ref.Slug, &ref.Lang, &status)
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
// site's host.
func previewURL(siteURL, path string) (string, error) {
	site, err := url.Parse(strings.TrimRight(siteURL, "/"))
	if siteURL == "" || err != nil || site.Host == "" || (site.Scheme != "http" && site.Scheme != "https") {
		// The raw value may carry credentials, so it is neither returned nor logged.
		return "", fiber.NewError(fiber.StatusConflict, "SITE_URL is not set to an http(s) address")
	}
	u := url.URL{Scheme: site.Scheme, User: site.User, Host: site.Host, Path: site.Path + path}
	return u.String(), nil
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
		out.Error = reachErrState(err)
	}
	if len(body) > previewBodyLimit {
		body = body[:previewBodyLimit]
		out.Truncated = true
	}
	if kind != previewJSONLD {
		out.Body = strings.ToValidUTF8(string(body), "\uFFFD")
		return out
	}
	for _, m := range jsonLDScript.FindAllSubmatch(body, -1) {
		block := json.RawMessage(strings.TrimSpace(string(m[1])))
		if json.Valid(block) {
			out.JSONLD = append(out.JSONLD, block)
		}
	}
	return out
}
