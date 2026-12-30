package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/publicapi"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/slug"
	"gocms/api/internal/terms"
	"gocms/api/openapi"
)

const (
	publicAPIBasePath = publicapi.Prefix
	publicAPILink     = `<` + publicapi.Prefix + `/openapi.json>; rel="service-desc"`
)

type publicTranslation struct {
	Lang string `json:"lang"`
	Slug string `json:"slug"`
	URL  string `json:"url"`
}

type publicEntry struct {
	ID               uuid.UUID           `json:"id"`
	Type             string              `json:"type"`
	Lang             string              `json:"lang"`
	Slug             string              `json:"slug"`
	TranslationGroup uuid.UUID           `json:"translation_group"`
	URL              string              `json:"url"`
	Title            string              `json:"title"`
	Body             json.RawMessage     `json:"body"`
	Fields           json.RawMessage     `json:"fields"`
	SEO              json.RawMessage     `json:"seo"`
	Excerpt          string              `json:"excerpt"`
	CommentsClosed   bool                `json:"comments_closed"`
	Cover            *content.Cover      `json:"cover"`
	PublishedAt      *time.Time          `json:"published_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
	Translations     []publicTranslation `json:"translations"`
	Terms            []terms.Summary     `json:"terms"`
	OGImageVersion   string              `json:"og_image_version,omitempty"`
}

const publicSearchMaxQuery = 200

// publicSearchMaxWords keeps each search cheap: every word is another lexeme to
// match and to highlight.
const publicSearchMaxWords = 12

// publicRetryAfter is how long a client should wait after a search or a list ran
// out of time, in seconds.
const publicRetryAfter = "5"

// listTooSlow is the detail of the 503 for a list whose read ran out of time.
const listTooSlow = "the list took too long, try again later"

type publicSearchHit struct {
	content.SearchHit
	URL string `json:"url"`
}

func registerPublicAPIRoutes(app *fiber.App, d Deps) {
	site := publicAPISiteURL(d.SiteURL)
	api := app.Group(publicAPIBasePath)
	api.Use(func(c fiber.Ctx) error {
		c.Set(fiber.HeaderLink, publicAPILink)
		err := c.Next()
		if errors.Is(err, db.ErrTimeout) {
			c.Set(fiber.HeaderRetryAfter, publicRetryAfter)
			return fiber.NewError(fiber.StatusServiceUnavailable, listTooSlow)
		}
		return err
	})
	get := func(route publicapi.Route, handler fiber.Handler, more ...fiber.Handler) {
		rest := make([]any, len(more))
		for i, h := range more {
			rest[i] = h
		}
		api.Get(route.Path, handler, rest...)
		api.Head(route.Path, handler, rest...)
	}

	get(publicapi.LanguagesRoute, func(c fiber.Ctx) error {
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, langs)
	})
	redirectList := newRedirectList(d.Redirects.List)
	get(publicapi.RedirectsRoute, limitBy(newRateLimiter(RedirectListRate), byClient(d), "too many redirect list requests, try again in a minute"), func(c fiber.Ctx) error {
		body, err := redirectList.get(c.Context())
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
		return c.Send(body)
	})
	get(publicapi.SettingsRoute, func(c fiber.Ctx) error {
		s, err := d.SiteSettings.Public(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
	get(publicapi.ContentModelRoute, func(c fiber.Ctx) error {
		manifest := publicContentModel(d).PublicManifest()
		c.Set(fiber.HeaderETag, strconv.Quote(manifest.ModelHash))
		c.Set(fiber.HeaderCacheControl, "public, no-cache")
		if c.Fresh() {
			return c.SendStatus(fiber.StatusNotModified)
		}
		return sendData(c, fiber.StatusOK, manifest)
	})
	get(publicapi.EntriesRoute, func(c fiber.Ctx) error {
		lang := publicapi.Query(c, publicapi.QueryLang)
		if lang == "" {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "lang is required")
		}
		limit, err := publicAPILimit(c, publicapi.EntriesRoute)
		if err != nil {
			return err
		}
		cursor, offset, err := publicAPIPosition(c, limit)
		if err != nil {
			return err
		}
		withCounts, err := publicAPIFlag("counts", publicapi.Query(c, publicapi.QueryCounts), true)
		if err != nil {
			return err
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, lang) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "unknown lang")
		}
		if cursor != nil {
			if err := storeKnownCursor(c, encodeCursor(*cursor), func() (bool, error) { return d.Store.HasPublishedCursor(c.Context(), *cursor) }); err != nil {
				return err
			}
		}
		typ := publicapi.Query(c, publicapi.QueryType)
		if typ != "" {
			if _, ok := publicContentModel(d).Type(typ); !ok {
				// Type keys are unbounded input, so the compatibility answer stays
				// out of shared caches.
				c.Set(fiber.HeaderCacheControl, "no-store")
			}
		}
		resolve, err := publicAPIFlag("resolve_media", publicapi.Query(c, publicapi.QueryResolveMedia), false)
		if err != nil {
			return err
		}
		fallback, err := publicFallback(c.Context(), d, langs)
		if err != nil {
			return err
		}
		counts := map[string]int64{}
		if withCounts {
			if counts, err = d.Store.PublishedCounts(c.Context(), typ, fallback); err != nil {
				return err
			}
		}
		var entries []content.Entry
		var more bool
		if !withCounts || int64(offset) < counts[lang] {
			if entries, more, err = d.Store.ListPublishedKeyset(c.Context(), lang, typ, limit, offset, cursor, fallback); err != nil {
				return err
			}
		}
		storeExistingPage(c, offset, entries)
		// The static export renders entry pages from this list, so it asks for
		// the detail route's library text and placeholders on body images.
		// Other list readers skip the media query.
		if resolve {
			if err := resolveEntryMedia(c.Context(), d.Media, entries, "", langs); err != nil {
				return err
			}
		}
		data, err := publicEntries(c.Context(), d, entries, langs, site)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": data, "next_cursor": nextCursor(entries, more), "counts": counts})
	})
	get(publicapi.SearchRoute, unlessFromSite(d, limitBy(newRateLimiter(d.PublicSearchRate), byClient(d), "too many searches, try again in a minute")), func(c fiber.Ctx) error {
		query := strings.TrimSpace(publicapi.Query(c, publicapi.QueryQ))
		if query == "" {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "q is required")
		}
		if utf8.RuneCountInString(query) > publicSearchMaxQuery {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "q is too long")
		}
		if len(strings.Fields(query)) > publicSearchMaxWords {
			return content.ValidationError{Field: "q", Msg: "q has more than 12 words"}
		}
		// PostgreSQL text rejects NUL and invalid UTF-8; catching them here keeps
		// them a 422 instead of a database error.
		if !utf8.ValidString(query) || strings.ContainsRune(query, 0) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "q is not valid text")
		}
		lang := publicapi.Query(c, publicapi.QueryLang)
		if lang == "" {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "lang is required")
		}
		limit, err := publicAPILimit(c, publicapi.SearchRoute)
		if err != nil {
			return err
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, lang) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "unknown lang")
		}
		hits, err := d.Store.SearchPublished(c.Context(), lang, query, limit)
		if err != nil {
			if errors.Is(err, content.ErrSearchTimeout) {
				c.Set(fiber.HeaderRetryAfter, publicRetryAfter)
				return fiber.NewError(fiber.StatusServiceUnavailable, "search took too long, try again later")
			}
			return err
		}
		urls, err := newEntryURLs(c.Context(), d, langs, site)
		if err != nil {
			return err
		}
		data := make([]publicSearchHit, 0, len(hits))
		for _, hit := range hits {
			data = append(data, publicSearchHit{SearchHit: hit, URL: urls.of(hit.Type, lang, hit.Slug)})
		}
		return c.JSON(fiber.Map{"data": data})
	})
	get(publicapi.CommentsRoute, func(c fiber.Ctx) error {
		// Other spellings uuid.Parse accepts would each be cached separately.
		id, err := uuid.Parse(c.Params("entry"))
		if err != nil || id.String() != c.Params("entry") {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		var types []string
		for _, typ := range publicContentModel(d).Manifest().Types {
			types = append(types, typ.Key)
		}
		list, more, err := d.Comments.ListApprovedForEntry(c.Context(), id, types)
		if err != nil {
			return err
		}
		c.Set("X-Cache-Tags", "comments:"+id.String())
		return c.JSON(fiber.Map{"data": list, "more": more})
	})
	get(publicapi.EntryRoute, func(c fiber.Ctx) error {
		entrySlug, validSlug := canonicalSlugParam(c)
		if !validSlug {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, c.Params("lang")) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if _, ok := publicContentModel(d).Type(c.Params("type")); !ok {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		fallback, err := publicFallback(c.Context(), d, langs)
		if err != nil {
			return err
		}
		entry, translations, termList, err := d.Store.GetPublished(c.Context(), c.Params("type"), c.Params("lang"), entrySlug, fallback)
		if err != nil {
			return err
		}
		localized := []content.Entry{entry}
		if err := resolveEntryMedia(c.Context(), d.Media, localized, entry.Lang, langs); err != nil {
			return err
		}
		urls, err := newEntryURLs(c.Context(), d, langs, site)
		if err != nil {
			return err
		}
		data := makePublicEntry(localized[0], translations, termList, urls, d.Store.PublicFields(localized[0]))
		return sendData(c, fiber.StatusOK, data)
	})
	get(publicapi.TermsRoute, func(c fiber.Ctx) error {
		if publicapi.HasQuery(c, publicapi.QueryOffset) {
			return fiber.NewError(fiber.StatusBadRequest, "offset is not supported; use cursor")
		}
		lang := publicapi.Query(c, publicapi.QueryLang)
		if lang == "" {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "lang is required")
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, lang) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "unknown lang")
		}
		limit, err := publicAPILimit(c, publicapi.TermsRoute)
		if err != nil {
			return err
		}
		cursor, err := publicTermCursor(publicapi.Query(c, publicapi.QueryCursor))
		if err != nil {
			return err
		}
		if cursor != nil {
			if err := storeKnownCursor(c, encodeTermCursor(*cursor), func() (bool, error) { return d.Terms.HasPublicCursor(c.Context(), *cursor) }); err != nil {
				return err
			}
		}
		list, more, err := d.Terms.ListPublicKeyset(c.Context(), publicapi.Query(c, publicapi.QueryTaxonomy), lang, limit, cursor)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "next_cursor": nextTermCursor(list, more)})
	})
	get(publicapi.TermEntriesRoute, func(c fiber.Ctx) error {
		termSlug, validSlug := canonicalSlugParam(c)
		if !validSlug {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		limit, err := publicAPILimit(c, publicapi.TermEntriesRoute)
		if err != nil {
			return err
		}
		cursor, offset, err := publicAPIPosition(c, limit)
		if err != nil {
			return err
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, c.Params("lang")) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		term, err := d.Terms.GetPublic(c.Context(), c.Params("taxonomy"), c.Params("lang"), termSlug)
		if err != nil {
			return err
		}
		if cursor != nil {
			if err := storeKnownCursor(c, encodeCursor(*cursor), func() (bool, error) { return d.Store.HasPublishedCursor(c.Context(), *cursor) }); err != nil {
				return err
			}
		}
		count, err := d.Terms.PublishedCount(c.Context(), term)
		if err != nil {
			return err
		}
		var entries []content.Entry
		var more bool
		if int64(offset) < count {
			if entries, more, err = d.Terms.ListEntriesKeyset(c.Context(), term.ID, limit, offset, cursor); err != nil {
				return err
			}
		}
		storeExistingPage(c, offset, entries)
		data, err := publicEntries(c.Context(), d, entries, langs, site)
		if err != nil {
			return err
		}
		translations, err := d.Terms.Translations(c.Context(), term)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{
			"data": data, "next_cursor": nextCursor(entries, more),
			"term": terms.CountedTerm{Term: term, Count: count}, "translations": translations,
		})
	})
	get(publicapi.TermRoute, func(c fiber.Ctx) error {
		termSlug, validSlug := canonicalSlugParam(c)
		if !validSlug {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, c.Params("lang")) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		term, err := d.Terms.GetPublic(c.Context(), c.Params("taxonomy"), c.Params("lang"), termSlug)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, term)
	})
	get(publicapi.MenuRoute, func(c fiber.Ctx) error {
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		if !activeLanguage(langs, c.Params("lang")) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		menu, err := d.Menus.Public(c.Context(), c.Params("location"), c.Params("lang"))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, menu)
	})
	get(publicapi.GlobalsRoute, func(c fiber.Ctx) error {
		values, found, err := d.Globals.Public(c.Context(), c.Params("lang"))
		if err != nil {
			return err
		}
		if !found {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		return sendData(c, fiber.StatusOK, values)
	})
	get(publicapi.OpenAPIRoute, func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "application/json; charset=utf-8")
		return c.Send(openapi.Public)
	})
	registerRendererPreviewRoute(api, d)
	api.Use(func(c fiber.Ctx) error {
		return fiber.NewError(fiber.StatusNotFound, "not found")
	})
}

func publicAPISiteURL(raw string) *url.URL {
	if raw == "" {
		raw = "http://localhost:8080"
	}
	site, err := url.Parse(raw)
	if err != nil || site.Scheme == "" || site.Host == "" {
		site, _ = url.Parse("http://localhost:8080")
	}
	if site.Path == "" {
		site.Path = "/"
	}
	return site
}

func publicContentModel(d Deps) *model.Model {
	if d.ContentModel != nil {
		return d.ContentModel
	}
	return content.DeclaredModel()
}

// publicAPILimit reads the limit parameter of route.
func publicAPILimit(c fiber.Ctx, route publicapi.Route) (int, error) {
	limit, ok := route.Limit(publicapi.Query(c, publicapi.QueryLimit))
	if !ok {
		return 0, fiber.NewError(fiber.StatusUnprocessableEntity, "limit must be a positive integer")
	}
	return limit, nil
}

// publicAPIFlag reads raw, the value of the boolean parameter name.
func publicAPIFlag(name, raw string, fallback bool) (bool, error) {
	switch raw {
	case "":
		return fallback, nil
	case "true", "false":
		return raw == "true", nil
	}
	return false, fiber.NewError(fiber.StatusUnprocessableEntity, name+" must be true or false")
}

// publicAPIPosition reads where in a list of entries to start: after a cursor,
// or after the entries that come before a numbered page.
func publicAPIPosition(c fiber.Ctx, limit int) (*content.PublishedCursor, int, error) {
	cursor, err := publicAPICursor(publicapi.Query(c, publicapi.QueryCursor))
	if err != nil {
		return nil, 0, err
	}
	page := publicapi.Query(c, publicapi.QueryPage)
	if cursor != nil && page != "" {
		return nil, 0, fiber.NewError(fiber.StatusUnprocessableEntity, "use page or cursor, not both")
	}
	offset, ok := publicapi.PageOffset(page, limit)
	if !ok {
		return nil, 0, fiber.NewError(fiber.StatusUnprocessableEntity,
			fmt.Sprintf("page must be a positive integer within the first %d entries; use cursor to read further", publicapi.MaxPagedEntries))
	}
	return cursor, offset, nil
}

func publicAPICursor(raw string) (*content.PublishedCursor, error) {
	if raw == "" {
		return nil, nil
	}
	var cursor db.Cursor
	if err := cursor.UnmarshalText([]byte(raw)); err != nil {
		return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "invalid cursor")
	}
	return &content.PublishedCursor{PublishedAt: cursor.At, ID: cursor.ID}, nil
}

func nextCursor(entries []content.Entry, more bool) *db.Cursor {
	if !more || len(entries) == 0 {
		return nil
	}
	last := entries[len(entries)-1]
	if last.PublishedAt == nil {
		return nil
	}
	return &db.Cursor{At: *last.PublishedAt, ID: last.ID}
}

func encodeCursor(cursor content.PublishedCursor) string {
	encoded, _ := db.Cursor{At: cursor.PublishedAt, ID: cursor.ID}.MarshalText() // a time and an id always encode
	return string(encoded)
}

// storeKnownCursor keeps a page out of shared caches unless its cursor is
// written the way a page gives it out, as encoded, and exists says the item it
// points at is still there. Made-up cursors are unbounded, and each would be
// stored under a key of its own.
func storeKnownCursor(c fiber.Ctx, encoded string, exists func() (bool, error)) error {
	if publicapi.Query(c, publicapi.QueryCursor) == encoded {
		if known, err := exists(); err != nil || known {
			return err
		}
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return nil
}

// storeExistingPage keeps a numbered page past the end of its list out of
// shared caches. Like made-up cursors, such pages are too many to store.
func storeExistingPage(c fiber.Ctx, offset int, entries []content.Entry) {
	if offset > 0 && len(entries) == 0 {
		c.Set(fiber.HeaderCacheControl, "no-store")
	}
}

func publicTermCursor(raw string) (*terms.PublicCursor, error) {
	if raw == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "invalid cursor")
	}
	var cursor terms.PublicCursor
	if err := json.Unmarshal(decoded, &cursor); err != nil || cursor.ID == uuid.Nil {
		return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "invalid cursor")
	}
	return &cursor, nil
}

func nextTermCursor(list []terms.CountedTerm, more bool) *string {
	if !more || len(list) == 0 {
		return nil
	}
	last := list[len(list)-1]
	encoded := encodeTermCursor(terms.PublicCursor{Taxonomy: last.Taxonomy, Name: last.Name, ID: last.ID})
	return &encoded
}

func encodeTermCursor(cursor terms.PublicCursor) string {
	raw, _ := json.Marshal(cursor) // two strings and a UUID always encode
	return base64.RawURLEncoding.EncodeToString(raw)
}

func activeLanguage(langs []content.Language, code string) bool {
	for _, lang := range langs {
		if lang.Code == code {
			return true
		}
	}
	return false
}

// settingsSnapshot returns the settings snapshot in memory, so following the
// language fallback rules and the homepages costs public entry reads no query.
// Deps without a snapshot, as in tools and tests, have neither.
func settingsSnapshot(ctx context.Context, d Deps) (settings.Public, error) {
	if d.SettingsCache == nil {
		return settings.Public{}, nil
	}
	return d.SettingsCache.Public(ctx)
}

func publicFallback(ctx context.Context, d Deps, langs []content.Language) (content.Fallback, error) {
	s, err := settingsSnapshot(ctx, d)
	if err != nil {
		return content.Fallback{}, err
	}
	for _, lang := range langs {
		if lang.IsDefault {
			return content.Fallback{Lang: lang.Code, Types: s.LanguageFallback.DefaultTypes()}, nil
		}
	}
	return content.Fallback{}, nil
}

// canonicalSlugParam reads a slug parameter as writes store it: percent-decoded
// and canonicalised. False is a slug the grammar refuses; no lookup may run for
// it, since PostgreSQL text cannot even hold invalid UTF-8.
func canonicalSlugParam(c fiber.Ctx) (string, bool) {
	decoded, err := url.PathUnescape(c.Params("slug"))
	if err != nil {
		return "", false
	}
	canonical, err := slug.Canonical(decoded)
	if err != nil {
		return "", false
	}
	return canonical, true
}

// entryURLs builds the absolute addresses of published entries.
type entryURLs struct {
	site     *url.URL
	langs    []redirects.Language
	model    *model.Model
	settings settings.Public
}

func newEntryURLs(ctx context.Context, d Deps, langs []content.Language, site *url.URL) (entryURLs, error) {
	s, err := settingsSnapshot(ctx, d)
	return entryURLs{site: site, langs: redirectLanguages(langs), model: publicContentModel(d), settings: s}, err
}

func (u entryURLs) of(typ, lang, slug string) string {
	ref := redirects.EntryRef{Type: typ, Slug: slug, Lang: lang, Homepage: u.settings.IsHomepage(typ, lang, slug)}
	return absolutePublicURL(u.site, redirects.EntryPathForModel(ref, u.langs, u.model))
}

func publicEntries(ctx context.Context, d Deps, entries []content.Entry, langs []content.Language, site *url.URL) ([]publicEntry, error) {
	translations, err := d.Store.PublishedTranslations(ctx, entries)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	termLists, err := d.Terms.SummariesForEntries(ctx, ids)
	if err != nil {
		return nil, err
	}
	covers, err := d.Store.PublicCovers(ctx, entries)
	if err != nil {
		return nil, err
	}
	urls, err := newEntryURLs(ctx, d, langs, site)
	if err != nil {
		return nil, err
	}
	out := make([]publicEntry, 0, len(entries))
	for _, entry := range entries {
		entry.Cover = covers[entry.ID]
		out = append(out, makePublicEntry(entry, translations[entry.ID], termLists[entry.ID], urls, d.Store.PublicFields(entry)))
	}
	return out, nil
}

func redirectLanguages(langs []content.Language) []redirects.Language {
	out := make([]redirects.Language, 0, len(langs))
	for _, lang := range langs {
		out = append(out, redirects.Language{Code: lang.Code, URLPrefix: lang.URLPrefix, IsDefault: lang.IsDefault})
	}
	return out
}

func makePublicEntry(entry content.Entry, translations []content.Translation, termList []terms.Summary, urls entryURLs, fields json.RawMessage) publicEntry {
	publicTranslations := make([]publicTranslation, 0, len(translations))
	for _, translation := range translations {
		publicTranslations = append(publicTranslations, publicTranslation{
			Lang: translation.Lang, Slug: translation.Slug, URL: urls.of(entry.Type, translation.Lang, translation.Slug),
		})
	}
	if termList == nil {
		termList = []terms.Summary{}
	}
	var cover *content.Cover
	if entry.Cover != nil {
		c := *entry.Cover
		c.URL = absolutePublicURL(urls.site, c.URL)
		cover = &c
	}
	return publicEntry{
		ID:               entry.ID,
		Type:             entry.Type,
		Lang:             entry.Lang,
		Slug:             entry.Slug,
		TranslationGroup: entry.TranslationGroup,
		URL:              urls.of(entry.Type, entry.Lang, entry.Slug),
		Title:            entry.Title,
		Body:             publicBody(entry.Body, urls.site),
		Fields:           fields,
		SEO:              absoluteSEOImage(entry.SEO, urls.site),
		Excerpt:          entry.Excerpt,
		CommentsClosed:   entry.CommentsClosed,
		Cover:            cover,
		PublishedAt:      entry.PublishedAt,
		UpdatedAt:        entry.UpdatedAt,
		Translations:     publicTranslations,
		Terms:            termList,
		OGImageVersion:   entry.ShareImageVersion,
	}
}

func absolutePublicURL(site *url.URL, value string) string {
	if value == "" {
		return value
	}
	ref, err := url.Parse(value)
	if err != nil {
		return value
	}
	return site.ResolveReference(ref).String()
}

// publicBody is body as visitors may see it: imported HTML blocks are
// dropped, so their raw markup never reaches the site; sections marked hidden
// are dropped; links and buttons whose target content.ValidLinkHref refuses
// are dropped, keeping a link's text; image srcs are made absolute; and an
// image's blurhash that content.ValidBlurhash refuses is dropped. The same
// applies to the blocks inside a section's columns and FAQ answers and
// to its images, buttons, cards and logos (a card or logo stays without its
// link); other section fields are returned as stored. A link that takes the
// addresses in the body over what a save accepts is dropped as well, see
// content.DropLinksOver. A body it cannot read is served empty rather than as
// stored.
func publicBody(body json.RawMessage, site *url.URL) json.RawMessage {
	var blocks []map[string]any
	if err := json.Unmarshal(body, &blocks); err != nil {
		return json.RawMessage(`[]`)
	}
	linksLeft := content.MaxBodyBytes
	blocks, changed := publicBlocks(blocks, site, &linksLeft)
	if !changed {
		return body
	}
	out, err := json.Marshal(blocks)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return out
}

// publicBlocks applies publicBody's rules to blocks and reports whether it
// changed anything. linksLeft is the room for the addresses of links in the
// rest of the body.
func publicBlocks(blocks []map[string]any, site *url.URL, linksLeft *int) ([]map[string]any, bool) {
	changed := false
	kept := blocks[:0]
	for _, block := range blocks {
		t, _ := block["_type"].(string)
		if t == content.ImportedHTMLType {
			changed = true
			continue
		}
		// Hidden follows the frontend, which treats every section-prefixed
		// type as a section, so a type this server does not know stays hidden.
		if strings.HasPrefix(t, content.SectionTypePrefix) {
			if settings, _ := block["settings"].(map[string]any); settings["hidden"] == true {
				changed = true
				continue
			}
		}
		if content.IsSection(t) {
			if publicSection(block, site, linksLeft) {
				changed = true
			}
		}
		if t == "button" {
			if !validPublicHref(block["href"]) {
				changed = true
				continue
			}
		}
		if dropUnsafeMarkDefs(block) {
			changed = true
		}
		if content.DropLinksOver(block, linksLeft) {
			changed = true
		}
		if t == "image" {
			if src, ok := block["src"].(string); ok && src != "" {
				if absolute := absolutePublicURL(site, src); absolute != src {
					block["src"] = absolute
					changed = true
				}
			}
			changed = dropForeignBlurhash(block) || changed
		}
		if t == "gallery" {
			images, _ := block["images"].([]any)
			for _, raw := range images {
				img, _ := raw.(map[string]any)
				changed = dropForeignBlurhash(img) || changed
			}
		}
		kept = append(kept, block)
	}
	return kept, changed
}

// publicSection cleans the blocks a section holds, a column's blocks and an
// FAQ answer's text blocks, drops its link targets that a button block may not
// have, and treats its images like image blocks.
func publicSection(section map[string]any, site *url.URL, linksLeft *int) bool {
	changed := dropUnsafeButtons(section)
	images := []any{section["image"], section["photo"]}
	cards, _ := section["cards"].([]any)
	for _, raw := range cards {
		if card, ok := raw.(map[string]any); ok {
			images = append(images, card["image"])
			changed = dropUnsafeButtons(card) || changed
		}
	}
	logos, _ := section["logos"].([]any)
	images = append(images, logos...)
	for _, raw := range slices.Concat(cards, logos) {
		item, _ := raw.(map[string]any)
		if href, has := item["href"]; has && !validPublicHref(href) {
			delete(item, "href")
			changed = true
		}
	}
	for _, raw := range images {
		img, _ := raw.(map[string]any)
		if src, ok := img["src"].(string); ok && src != "" {
			if absolute := absolutePublicURL(site, src); absolute != src {
				img["src"] = absolute
				changed = true
			}
		}
		changed = dropForeignBlurhash(img) || changed
	}
	clean := func(raw any) ([]any, bool) {
		list, ok := raw.([]any)
		if !ok {
			return nil, false
		}
		blocks := make([]map[string]any, 0, len(list))
		for _, item := range list {
			block, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			blocks = append(blocks, block)
		}
		kept, blockChanged := publicBlocks(blocks, site, linksLeft)
		out := make([]any, len(kept))
		for i, block := range kept {
			out[i] = block
		}
		return out, blockChanged
	}
	for _, key := range []struct{ list, field string }{{"columns", "blocks"}, {"items", "answer"}} {
		items, _ := section[key.list].([]any)
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if blocks, itemChanged := clean(item[key.field]); itemChanged {
				item[key.field] = blocks
				changed = true
			}
		}
	}
	return changed
}

// dropForeignBlurhash removes the blurhash of an image when the media library
// cannot have made it, and reports whether it did.
func dropForeignBlurhash(img map[string]any) bool {
	raw, present := img["blurhash"]
	if hash, _ := raw.(string); !present || content.ValidBlurhash(hash) {
		return false
	}
	delete(img, "blurhash")
	return true
}

func validPublicHref(raw any) bool {
	href, _ := raw.(string)
	return content.ValidLinkHref(href)
}

// dropUnsafeButtons removes from the buttons of a section or card the ones
// whose target content.ValidLinkHref refuses, and reports whether it did. A
// CTA carries one button rather than a list.
func dropUnsafeButtons(holder map[string]any) bool {
	changed := false
	if holder["_type"] == "sectionCta" {
		if button, ok := holder["button"].(map[string]any); ok && !validPublicHref(button["href"]) {
			delete(holder, "button")
			changed = true
		}
	}
	buttons, _ := holder["buttons"].([]any)
	kept := slices.DeleteFunc(slices.Clone(buttons), func(raw any) bool {
		button, _ := raw.(map[string]any)
		return !validPublicHref(button["href"])
	})
	if len(kept) == len(buttons) {
		return changed
	}
	holder["buttons"] = kept
	return true
}

// dropUnsafeMarkDefs removes from block the mark definitions that carry an
// href content.ValidLinkHref refuses (and links with no href), and their keys
// from the spans' marks, so the text stays and the target does not. It
// reports whether it changed anything.
func dropUnsafeMarkDefs(block map[string]any) bool {
	defs, ok := block["markDefs"].([]any)
	if !ok {
		return false
	}
	dropped := map[string]bool{}
	keptDefs := make([]any, 0, len(defs))
	for _, raw := range defs {
		def, _ := raw.(map[string]any)
		rawHref, hasHref := def["href"]
		href, _ := rawHref.(string)
		if (hasHref || def["_type"] == "link") && !content.ValidLinkHref(href) {
			if k, ok := def["_key"].(string); ok {
				dropped[k] = true
			}
			continue
		}
		keptDefs = append(keptDefs, raw)
	}
	if len(keptDefs) == len(defs) {
		return false
	}
	block["markDefs"] = keptDefs
	children, _ := block["children"].([]any)
	for _, raw := range children {
		child, _ := raw.(map[string]any)
		marks, ok := child["marks"].([]any)
		if !ok {
			continue
		}
		keptMarks := make([]any, 0, len(marks))
		for _, m := range marks {
			if k, _ := m.(string); !dropped[k] {
				keptMarks = append(keptMarks, m)
			}
		}
		child["marks"] = keptMarks
	}
	return true
}

func absoluteSEOImage(raw json.RawMessage, site *url.URL) json.RawMessage {
	var seo map[string]any
	if err := json.Unmarshal(raw, &seo); err != nil {
		return raw
	}
	image, ok := seo["og_image"].(string)
	if !ok || image == "" {
		return raw
	}
	if absolute := absolutePublicURL(site, image); absolute != image {
		seo["og_image"] = absolute
		out, err := json.Marshal(seo)
		if err == nil {
			return out
		}
	}
	return raw
}
