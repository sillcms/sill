// Package seocheck lists the published entries whose served page hurts search
// or AI answers: missing or long SEO text, images without alt text, no share
// image, and entries left out of the sitemap or llms.txt.
//
// The renderer decides what a page serves, in TypeScript (web/src/lib/seo.ts,
// sitemap.ts and llms.ts). The rules here mirror those files; the shared cases
// in web/test/entry-seo.json run against both, so a change on one side fails
// a test until the other follows. Entry paths come from redirects.EntryPath,
// which web/test/site-paths.json pins the same way.
package seocheck

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
)

// Flag codes, in the order the summary lists them.
const (
	SEOTitleMissing       = "seo_title_missing"
	SEOTitleLong          = "seo_title_long"
	SEODescriptionMissing = "seo_description_missing"
	SEODescriptionLong    = "seo_description_long"
	ExcerptMissing        = "excerpt_missing"
	ImageAltMissing       = "image_alt_missing"
	ShareImageMissing     = "share_image_missing"
	NotInSitemap          = "not_in_sitemap"
	NotInLLMsTxt          = "not_in_llms_txt"
	NoindexLinkedFromMenu = "noindex_linked_from_menu"
	AIUsageWiderThanSite  = "ai_usage_wider_than_site"
)

// Codes lists every flag code.
var Codes = []string{
	SEOTitleMissing, SEOTitleLong, SEODescriptionMissing, SEODescriptionLong, ExcerptMissing,
	ImageAltMissing, ShareImageMissing, NotInSitemap, NotInLLMsTxt, NoindexLinkedFromMenu,
	AIUsageWiderThanSite,
}

// Search results cut titles at about 60 characters and descriptions at about
// 160, so text past those lengths does not show.
const (
	maxTitleRunes       = 60
	maxDescriptionRunes = 160
	// llms.txt lists the newest 50 entries of each type but pages in each language (llmsText).
	llmsEntriesPerType = 50
)

type ValidationError struct{ Msg, Field string }

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

// Flag is one problem. MediaIDs names the images behind image_alt_missing.
type Flag struct {
	Code     string      `json:"code"`
	MediaIDs []uuid.UUID `json:"media_ids,omitempty"`
}

// Entry is one published entry with at least one flag.
type Entry struct {
	ID    uuid.UUID `json:"id"`
	Title string    `json:"title"`
	Lang  string    `json:"lang"`
	Type  string    `json:"type"`
	Flags []Flag    `json:"flags"`
}

// Filter narrows the report. Empty fields match everything.
type Filter struct {
	Flag string
	Lang string
	Type string
	// AuthorID limits the report to one author's entries, for a caller who
	// may only read their own.
	AuthorID *uuid.UUID
	Limit    int
	Offset   int
}

// Report is one page of flagged entries. Total counts the flagged entries
// that match the whole filter; Checked and Summary cover every published
// entry that matches Lang and Type, whatever its flags.
type Report struct {
	Entries []Entry        `json:"data"`
	Total   int            `json:"total"`
	Checked int            `json:"checked"`
	Summary map[string]int `json:"summary"`
}

type Store struct {
	pool     *pgxpool.Pool
	settings settings.PublicSource
	siteName string
}

// NewStore reads entries, media and menus from pool, and the settings the
// renderer sees from site. siteName is the renderer's SITE_NAME, used for
// %site% when a language has no site name of its own.
func NewStore(pool *pgxpool.Pool, site settings.PublicSource, siteName string) *Store {
	return &Store{pool: pool, settings: site, siteName: siteName}
}

// Seo is the stored SEO object of an entry.
type Seo struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Canonical   string `json:"canonical"`
	Robots      string `json:"robots"`
	OGImage     string `json:"og_image"`
	// AIUsage overrides the site's AI usage policy for this entry's page.
	AIUsage settings.AIPolicy `json:"ai_usage"`
}

// image is one body image: a top-level image block or a gallery item.
type image struct {
	Src        string `json:"src"`
	Alt        string `json:"alt"`
	Decorative bool   `json:"decorative"`
	block      bool
}

type row struct {
	id          uuid.UUID
	typ, slug   string
	lang, title string
	excerpt     string
	seo         Seo
	coverURL    string
	images      []image
	// place is 1 for the newest published entry of its language and type,
	// counted over every author.
	place int64
}

// Check builds the report. It reads every published entry in the filter's
// language and type: the flags, and so the paging, depend on all of them.
func (s *Store) Check(ctx context.Context, f Filter) (Report, error) {
	if f.Flag != "" && !slices.Contains(Codes, f.Flag) {
		return Report{}, ValidationError{Msg: "flag is not a known flag code", Field: "flag"}
	}
	if f.Type != "" && f.Type != "post" && f.Type != "page" {
		return Report{}, ValidationError{Msg: "type must be post or page", Field: "type"}
	}
	site, err := s.settings.Public(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("load site settings: %w", err)
	}
	langs, err := s.languages(ctx)
	if err != nil {
		return Report{}, err
	}
	rows, err := s.published(ctx, f)
	if err != nil {
		return Report{}, err
	}
	media, err := s.mediaAlt(ctx, rows)
	if err != nil {
		return Report{}, err
	}
	linked, err := s.inMenus(ctx, rows, site)
	if err != nil {
		return Report{}, err
	}
	inLLMs := llmsMembers(rows, langs, site)
	policy := sitePolicy(site)

	out := Report{Entries: []Entry{}, Checked: len(rows), Summary: make(map[string]int, len(Codes))}
	for _, code := range Codes {
		out.Summary[code] = 0
	}
	for _, r := range rows {
		flags := flagsFor(r, site, s.siteName, langs, media, linked[r.id], inLLMs[r.id])
		if widerThanSite(r.seo.AIUsage, policy) {
			flags = append(flags, Flag{Code: AIUsageWiderThanSite})
		}
		for _, fl := range flags {
			out.Summary[fl.Code]++
		}
		if len(flags) == 0 || (f.Flag != "" && !slices.ContainsFunc(flags, func(fl Flag) bool { return fl.Code == f.Flag })) {
			continue
		}
		out.Total++
		if out.Total <= f.Offset || len(out.Entries) >= f.Limit {
			continue
		}
		out.Entries = append(out.Entries, Entry{ID: r.id, Title: r.title, Lang: r.lang, Type: r.typ, Flags: flags})
	}
	return out, nil
}

func (s *Store) languages(ctx context.Context) ([]redirects.Language, error) {
	rows, err := s.pool.Query(ctx, `SELECT code, url_prefix, is_default FROM languages WHERE active ORDER BY is_default DESC, code`)
	if err != nil {
		return nil, fmt.Errorf("load languages: %w", err)
	}
	langs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (redirects.Language, error) {
		var l redirects.Language
		return l, r.Scan(&l.Code, &l.URLPrefix, &l.IsDefault)
	})
	if err != nil {
		return nil, fmt.Errorf("load languages: %w", err)
	}
	return langs, nil
}

// published loads the published entries newest first, as the renderer's
// entry list orders them, with their body images pulled out in SQL so the
// rest of the body never leaves the database. Each entry's place among the
// newest entries of its language and type is counted over every author, as
// llms.txt counts it, before the author filter drops other authors' entries.
func (s *Store) published(ctx context.Context, f Filter) ([]row, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.type, e.slug, e.lang, e.title, e.excerpt, e.seo,
			COALESCE((SELECT '/media/' || m.storage_key FROM media m WHERE m.id = e.cover_media_id AND m.status = 'live'), ''),
			jsonb_path_query_array(e.body, '$[*] ? (@._type == "image")'),
			jsonb_path_query_array(e.body, '$[*] ? (@._type == "gallery").images[*]'),
			e.place
		FROM (
			SELECT id, type, slug, lang, title, excerpt, seo, cover_media_id, body, author_id, published_at,
				row_number() OVER (PARTITION BY lang, type ORDER BY published_at DESC NULLS LAST, id DESC) AS place
			FROM entries
			WHERE status = 'published' AND ($1 = '' OR lang = $1) AND ($2 = '' OR type = $2) AND type = ANY($4::text[])
				AND lang IN (SELECT code FROM languages WHERE active)
		) e
		WHERE $3::uuid IS NULL OR e.author_id = $3
		ORDER BY e.published_at DESC NULLS LAST, e.id DESC`, f.Lang, f.Type, f.AuthorID, content.DeclaredModel().PageTypeKeys())
	if err != nil {
		return nil, fmt.Errorf("load published entries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(cr pgx.CollectableRow) (row, error) {
		var r row
		var seo, blocks, gallery []byte
		if err := cr.Scan(&r.id, &r.typ, &r.slug, &r.lang, &r.title, &r.excerpt, &seo, &r.coverURL, &blocks, &gallery, &r.place); err != nil {
			return r, err
		}
		// A malformed stored value counts as empty, as it renders.
		_ = json.Unmarshal(content.CheckedSEO(seo), &r.seo)
		var top, items []image
		_ = json.Unmarshal(blocks, &top)
		_ = json.Unmarshal(gallery, &items)
		for i := range top {
			top[i].block = true
		}
		r.images = append(top, items...)
		return r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("load published entries: %w", err)
	}
	return out, nil
}

// mediaFile is a live media item a body image points at.
type mediaFile struct {
	id  uuid.UUID
	alt string
	// translated holds the alt text saved per non-default language.
	translated map[string]string
}

// mediaAlt loads, in one query, the media items behind every body image.
func (s *Store) mediaAlt(ctx context.Context, entries []row) (map[string]mediaFile, error) {
	var keys []string
	for _, r := range entries {
		for _, img := range r.images {
			if key, ok := strings.CutPrefix(img.Src, "/media/"); ok && key != "" {
				keys = append(keys, key)
			}
		}
	}
	out := map[string]mediaFile{}
	if len(keys) == 0 {
		return out, nil
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	rows, err := s.pool.Query(ctx, `SELECT m.storage_key, m.id, m.alt,
			COALESCE(jsonb_object_agg(mt.lang, mt.alt) FILTER (WHERE mt.media_id IS NOT NULL), '{}'::jsonb)
		FROM media m LEFT JOIN media_translations mt ON mt.media_id = m.id
		WHERE m.status = 'live' AND m.storage_key = ANY($1::text[])
		GROUP BY m.id`, keys)
	if err != nil {
		return nil, fmt.Errorf("load body media: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var m mediaFile
		var translated []byte
		if err := rows.Scan(&key, &m.id, &m.alt, &translated); err != nil {
			return nil, fmt.Errorf("load body media: %w", err)
		}
		if err := json.Unmarshal(translated, &m.translated); err != nil {
			return nil, fmt.Errorf("load body media: %w", err)
		}
		out[key] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load body media: %w", err)
	}
	return out, nil
}

// inMenus returns, from one query, which noindex entries a menu item links to.
func (s *Store) inMenus(ctx context.Context, entries []row, site settings.Public) (map[uuid.UUID]bool, error) {
	var ids []uuid.UUID
	for _, r := range entries {
		if HasNoindex(r.typ, r.seo, site) {
			ids = append(ids, r.id)
		}
	}
	out := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT entry_id FROM menu_items WHERE entry_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("load menu links: %w", err)
	}
	linked, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("load menu links: %w", err)
	}
	for _, id := range linked {
		out[id] = true
	}
	return out, nil
}

func flagsFor(r row, site settings.Public, siteName string, langs []redirects.Language, media map[string]mediaFile, linked, inLLMs bool) []Flag {
	var flags []Flag
	add := func(code string) { flags = append(flags, Flag{Code: code}) }
	resolved := ResolveEntrySeo(EntrySeoInput{Type: r.typ, Lang: r.lang, Title: r.title, Excerpt: r.excerpt, Seo: r.seo, CoverURL: r.coverURL}, site, siteName)
	switch {
	case !hasText(resolved.Title):
		add(SEOTitleMissing)
	case utf8.RuneCountInString(resolved.Title) > maxTitleRunes:
		add(SEOTitleLong)
	}
	switch {
	case !hasText(resolved.Description):
		add(SEODescriptionMissing)
	case utf8.RuneCountInString(resolved.Description) > maxDescriptionRunes:
		add(SEODescriptionLong)
	}
	if !hasText(r.excerpt) {
		add(ExcerptMissing)
	}
	if ids, missing := missingAlt(r, langs, media); missing {
		flags = append(flags, Flag{Code: ImageAltMissing, MediaIDs: ids})
	}
	if !hasText(resolved.OGImage) {
		add(ShareImageMissing)
	}
	noindex := HasNoindex(r.typ, r.seo, site)
	if noindex {
		add(NotInSitemap)
	}
	if !inLLMs {
		add(NotInLLMsTxt)
	}
	if noindex && linked {
		add(NoindexLinkedFromMenu)
	}
	return flags
}

// missingAlt mirrors the public entry response (httpapi.applyMediaText): a
// top-level image block with no alt of its own takes the media library's alt
// for the entry's language, a gallery item does not, and a decorative image
// needs none.
func missingAlt(r row, langs []redirects.Language, media map[string]mediaFile) ([]uuid.UUID, bool) {
	defaultLang := slices.ContainsFunc(langs, func(l redirects.Language) bool { return l.Code == r.lang && l.IsDefault })
	var ids []uuid.UUID
	missing := false
	for _, img := range r.images {
		if img.Decorative || img.Alt != "" {
			continue
		}
		key, _ := strings.CutPrefix(img.Src, "/media/")
		file, known := media[key]
		if known && img.block && libraryAlt(file, r.lang, defaultLang) != "" {
			continue
		}
		missing = true
		if known && !slices.Contains(ids, file.id) {
			ids = append(ids, file.id)
		}
	}
	return ids, missing
}

// libraryAlt is media.Store.TextsForStorageKeys's alt: a saved translation
// wins outside the default language, even an empty one.
func libraryAlt(m mediaFile, lang string, defaultLang bool) string {
	if alt, ok := m.translated[lang]; ok && !defaultLang {
		return alt
	}
	return m.alt
}

// llmsMembers mirrors llmsText: with the file switched on, it lists every
// page and the newest 50 entries of each other type in each language (by
// place, so over every author), each by a link that must exist (with Markdown copies on, the
// entry's Markdown copy).
func llmsMembers(entries []row, langs []redirects.Language, site settings.Public) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	if !surfaceOn(site, func(s settings.AgentSurfaces) *bool { return s.LLMsTxt }) {
		return out
	}
	mirrors := surfaceOn(site, func(s settings.AgentSurfaces) *bool { return s.MarkdownCopies })
	for _, r := range entries {
		if r.typ != "page" && r.place > llmsEntriesPerType {
			continue
		}
		if mirrors && !hasMirror(r, langs, site) {
			continue
		}
		out[r.id] = true
	}
	return out
}

// hasMirror mirrors markdownMirrorPath(entryPath(...)) != "": a language's
// configured home lives at the language root, which always has a mirror.
func hasMirror(r row, langs []redirects.Language, site settings.Public) bool {
	if home := site.Languages[r.lang].Home; home != nil && home.Type == r.typ && home.Slug == r.slug {
		return true
	}
	return redirects.MarkdownMirrorPath(redirects.EntryPath(redirects.EntryRef{Type: r.typ, Slug: r.slug, Lang: r.lang}, langs)) != ""
}

// sitePolicy mirrors resolveAIPolicy in web/src/lib/aipolicy.ts: a stored
// switch wins over the environment. While the stored settings are unreadable
// every use counts as reserved, as rememberSettings in web/src/lib/cms.ts has it.
func sitePolicy(site settings.Public) settings.AIPolicyDefault {
	if site.AgentSettingsUnreadable {
		return settings.AIPolicyDefault{}
	}
	fallback := site.AIPolicyDefault
	if site.AgentSettings == nil {
		return fallback
	}
	stored := site.AgentSettings.AIPolicy
	pick := func(v *bool, def bool) bool {
		if v != nil {
			return *v
		}
		return def
	}
	return settings.AIPolicyDefault{
		Search: pick(stored.Search, fallback.Search), AIInput: pick(stored.AIInput, fallback.AIInput), AITrain: pick(stored.AITrain, fallback.AITrain),
	}
}

// widerThanSite reports whether the entry allows a use the site reserves.
func widerThanSite(entry settings.AIPolicy, site settings.AIPolicyDefault) bool {
	wider := func(v *bool, allowed bool) bool { return v != nil && *v && !allowed }
	return wider(entry.Search, site.Search) || wider(entry.AIInput, site.AIInput) || wider(entry.AITrain, site.AITrain)
}

// surfaceOn mirrors agentswitches.ts: a switch left unset is on.
func surfaceOn(site settings.Public, pick func(settings.AgentSurfaces) *bool) bool {
	if site.AgentSettings == nil {
		return true
	}
	if v := pick(site.AgentSettings.Surfaces); v != nil {
		return *v
	}
	return true
}

// EntrySeoInput is the part of an entry resolveEntrySeo reads. CoverURL is
// the live cover's site path, or empty.
type EntrySeoInput struct {
	Type     string `json:"type"`
	Lang     string `json:"lang"`
	Title    string `json:"title"`
	Excerpt  string `json:"excerpt"`
	Seo      Seo    `json:"seo"`
	CoverURL string `json:"cover_url"`
}

// ResolvedSeo is what the page head serves.
type ResolvedSeo struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Robots      string `json:"robots"`
	OGImage     string `json:"og_image"`
}

// ResolveEntrySeo mirrors resolveEntrySeo in web/src/lib/seo.ts. The site
// name is the language's own, or fallbackName (SITE_NAME) when it has none,
// as siteNameFor in web/src/lib/site.ts.
func ResolveEntrySeo(e EntrySeoInput, site settings.Public, fallbackName string) ResolvedSeo {
	tpl := typeTemplates(e.Type, site)
	siteName := cmp.Or(site.Languages[e.Lang].SiteName, fallbackName)
	description := firstText(e.Seo.Description, e.Excerpt)
	render := func(template string) string {
		if template == "" {
			return ""
		}
		return renderTemplate(template, e.Title, description, siteName)
	}
	return ResolvedSeo{
		Title:       firstText(e.Seo.Title, render(tpl.Title), e.Title),
		Description: firstText(e.Seo.Description, render(tpl.Description), e.Excerpt, site.Languages[e.Lang].Description),
		Robots:      EntryRobots(e.Type, e.Seo, site),
		OGImage:     firstText(e.Seo.OGImage, e.CoverURL, site.DefaultShareImage),
	}
}

func typeTemplates(typ string, site settings.Public) settings.SEOTypeTemplates {
	switch typ {
	case "post":
		return site.SEOTemplates.Post
	case "page":
		return site.SEOTemplates.Page
	}
	return settings.SEOTypeTemplates{}
}

// EntryRobots mirrors entryRobots in web/src/lib/seo.ts.
func EntryRobots(typ string, seo Seo, site settings.Public) string {
	if hasText(seo.Robots) {
		return seo.Robots
	}
	if typeTemplates(typ, site).Noindex {
		return "noindex"
	}
	return ""
}

// HasNoindex mirrors hasNoindex in web/src/lib/sitemap.ts.
func HasNoindex(typ string, seo Seo, site settings.Public) bool {
	return strings.Contains(strings.ToLower(EntryRobots(typ, seo, site)), "noindex")
}

var templateVarRe = regexp.MustCompile(`%[a-z_]+%`)

// renderTemplate mirrors renderTermTemplate in web/src/lib/terms.ts.
func renderTemplate(template, title, description, siteName string) string {
	return templateVarRe.ReplaceAllStringFunc(template, func(token string) string {
		switch token {
		case "%title%":
			return title
		case "%description%":
			return description
		case "%site%":
			return siteName
		}
		return token
	})
}

// hasText and firstText mirror firstText in web/src/lib/terms.ts: a value
// counts when it has non-space text, and is returned as stored. Whitespace is
// what JavaScript's trim() strips (jsSpace).
func hasText(s string) bool { return strings.TrimFunc(s, jsSpace) != "" }

// jsSpace reports whether trim() strips r: Unicode space separators (Zs),
// the ASCII controls tab to carriage return, U+FEFF and the two line and
// paragraph separators. Unlike unicode.IsSpace, it keeps U+0085.
func jsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', '\uFEFF', '\u2028', '\u2029':
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func firstText(values ...string) string {
	for _, v := range values {
		if hasText(v) {
			return v
		}
	}
	return ""
}
