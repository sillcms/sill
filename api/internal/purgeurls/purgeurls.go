// Package purgeurls turns published cache tags into the public URLs that carry
// them, for CDNs that can purge only by URL. The tag each page sends is set in
// web/src/lib/cache-tags.ts; the path rules come from the redirects package.
package purgeurls

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
	"gocms/api/internal/model/types"
	"gocms/api/internal/publicapi"
	"gocms/api/internal/redirects"
	"gocms/api/internal/sitecache"
)

// agentIndexes carry the list tag of every declared type and language.
var agentIndexes = []string{"/llms.txt", "/llms-full.txt", "/sitemap.md", "/AGENTS.md"}

// siteFiles carry only the site tag.
var siteFiles = []string{"/robots.txt", "/sitemap-index.xml", "/.well-known/tdmrep.json"}

type language struct {
	redirects.Language
	active bool
}

type entry struct {
	id              uuid.UUID
	typ, slug, lang string
}

type expansion struct {
	q        redirects.Querier
	base     string
	mediaURL func(key string) string
	langs    []language
	refs     []redirects.Language
	homes    map[uuid.UUID]bool
	homepage map[string]bool
	fallback map[string]bool
	model    *model.Model
	counts   map[[2]string]int
	seen     map[string]bool
	paths    []string
}

var expansionModel = sync.OnceValue(func() *model.Model {
	m, err := types.Model()
	if err != nil {
		panic("declared content model: " + err.Error())
	}
	return m
})

// Expand returns the absolute URLs, under base, of the pages that carry any of
// tags: entry, comments and group tags give the entry pages and their markdown
// mirrors, comments tags also the public API's comment list,
// term tags the term archive and the pages of its published entries, list tags
// the blog, feed, sitemaps, term archives and agent indexes, lang tags every
// page of the language, and site every page of the site. Media and media-file
// tags give the file's /media/ URL and every resized copy the site can link;
// a media tag finds the file only while its row is live. With mediaURL, which
// returns a key's public media object URL or "", they also give the resized
// copies linked by that URL, and the URL itself when it is under base. Tags
// with no URL form
// (public-api, redirects) are skipped. Media files come first, then the pages
// of entry, comments and group tags, then term archives and the entries of those terms,
// and the language- and site-wide fill last, so a
// caller that caps the list cuts the broad part. Archives list one page past
// their current count, so a list that just lost an entry also purges the page
// it no longer fills; purging a missing page is harmless.
func Expand(ctx context.Context, q redirects.Querier, base string, mediaURL func(key string) string, tags []string) ([]string, error) {
	return expand(ctx, q, base, mediaURL, expansionModel(), tags)
}

func expand(ctx context.Context, q redirects.Querier, base string, mediaURL func(key string) string, contentModel *model.Model, tags []string) ([]string, error) {
	base = strings.TrimSuffix(base, "/")
	var entryIDs, groupIDs, termIDs, mediaIDs []uuid.UUID
	var fullLangs, mediaKeys []string
	listLangs := map[string][]string{}
	versions := map[string][]string{}
	site := false
	var addresses []string
	for _, tag := range tags {
		if rest, ok := strings.CutPrefix(tag, media.FileVersionTagPrefix); ok {
			if version, key, ok := strings.Cut(rest, ":"); ok && key != "" {
				versions[key] = append(versions[key], version)
			}
			continue
		}
		if key, ok := strings.CutPrefix(tag, media.FileTagPrefix); ok {
			if key != "" {
				mediaKeys = append(mediaKeys, key)
			}
			continue
		}
		if p, ok := strings.CutPrefix(tag, deploy.PathTagPrefix); ok {
			addresses = append(addresses, addressPaths(p)...)
			continue
		}
		kind, value, _ := strings.Cut(tag, ":")
		switch kind {
		case "site":
			site = true
		case "media":
			if id, err := uuid.Parse(value); err == nil {
				mediaIDs = append(mediaIDs, id)
			}
		case "entry", "comments", "group", "term":
			id, err := uuid.Parse(value)
			if err != nil {
				continue
			}
			switch kind {
			case "entry":
				entryIDs = append(entryIDs, id)
			case "comments":
				entryIDs = append(entryIDs, id)
				// A comment taken down must not stay readable in the API's list.
				addresses = append(addresses, publicapi.Prefix+"/comments/"+id.String())
			case "group":
				groupIDs = append(groupIDs, id)
			default:
				termIDs = append(termIDs, id)
			}
		case "list":
			typ, lang, _ := strings.Cut(value, ":")
			listLangs[typ] = append(listLangs[typ], lang)
		case "lang":
			fullLangs = append(fullLangs, value)
		}
	}
	x := &expansion{q: q, base: base, mediaURL: mediaURL, model: contentModel, seen: map[string]bool{}}
	if err := x.load(ctx); err != nil {
		return nil, err
	}
	x.add(addresses...)
	if err := x.media(ctx, mediaIDs, mediaKeys, versions); err != nil {
		return nil, err
	}
	if err := x.entries(ctx, entryIDs, groupIDs, nil, nil); err != nil {
		return nil, err
	}
	if err := x.terms(ctx, termIDs, nil); err != nil {
		return nil, err
	}
	// Every edit of an entry carries its terms' tags, so a large term's
	// entries must not push the edited entry past the cap.
	if err := x.entries(ctx, nil, nil, termIDs, nil); err != nil {
		return nil, err
	}
	if site {
		fullLangs = x.activeCodes()
	}
	for _, code := range fullLangs {
		// A language-wide purge covers the archive of every declared type.
		for _, typ := range x.model.Manifest().Types {
			listLangs[typ.Key] = append(listLangs[typ.Key], code)
		}
	}
	anyList := len(listLangs) > 0
	if anyList || len(termIDs) > 0 {
		for _, code := range x.activeCodes() {
			x.add(redirects.SitemapPath(code))
		}
	}
	if anyList {
		x.add(agentIndexes...)
	}
	for _, code := range fullLangs {
		x.add(redirects.HomePath(code, x.refs))
	}
	if site {
		x.add(siteFiles...)
		// Switching a language off purges only site, and its sitemap goes with it.
		for _, l := range x.langs {
			x.add(redirects.SitemapPath(l.Code))
		}
	}
	feedLangs := []string{}
	for _, typ := range x.model.Manifest().Types {
		for _, code := range listLangs[typ.Key] {
			if typ.Key != "page" && !slices.Contains(feedLangs, code) {
				feedLangs = append(feedLangs, code)
			}
			x.typeArchive(typ.Key, code)
			// Languages that show the default language's entries list them too.
			if code == x.defaultCode() && x.fallback[typ.Key] {
				for _, other := range x.activeCodes() {
					x.typeArchive(typ.Key, other)
				}
			}
		}
	}
	for _, code := range feedLangs {
		x.add(redirects.FeedPath(code))
	}
	if err := x.terms(ctx, nil, listLangs["post"]); err != nil {
		return nil, err
	}
	if err := x.entries(ctx, nil, nil, nil, fullLangs); err != nil {
		return nil, err
	}
	urls := make([]string, len(x.paths))
	for i, p := range x.paths {
		// The CDN files a page under the canonical encoded spelling of its
		// address, so the purge must name that spelling, not the stored raw one.
		urls[i] = base + redirects.PagePath(p)
	}
	return urls, nil
}

// addressPaths returns the URLs a path tag can name: the address itself, the
// trailing-slash page it redirects to, and the markdown mirror or inverse page.
func addressPaths(p string) []string {
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			p = "/"
		}
	}
	if strings.HasSuffix(p, ".md") {
		if page := redirects.MarkdownMirrorPage(p); page != "" {
			return []string{p, page}
		}
		return []string{p}
	}
	paths := []string{p}
	page := p
	if page != "/" && !strings.HasSuffix(page, "/") {
		page += "/"
	}
	if page != p {
		paths = append(paths, page)
	}
	if mirror := redirects.MarkdownMirrorPath(page); mirror != "" {
		paths = append(paths, mirror)
	}
	return paths
}

func (x *expansion) add(paths ...string) {
	for _, p := range paths {
		if p != "" && !x.seen[p] {
			x.seen[p] = true
			x.paths = append(x.paths, p)
		}
	}
}

func (x *expansion) activeCodes() []string {
	var codes []string
	for _, l := range x.langs {
		if l.active {
			codes = append(codes, l.Code)
		}
	}
	return codes
}

func (x *expansion) defaultCode() string {
	for _, l := range x.langs {
		if l.IsDefault {
			return l.Code
		}
	}
	return ""
}

// archive adds an archive's first page, every later page n entries fill, and
// the page after those.
func (x *expansion) archive(base string, n int) {
	x.add(base)
	for page := 2; page <= (n+redirects.ArchivePageSize-1)/redirects.ArchivePageSize+1; page++ {
		x.add(redirects.PagedPath(base, page))
	}
}

func (x *expansion) typeArchive(typ, code string) {
	base := redirects.EntryListPathForModel(typ, code, x.refs, x.model)
	if base == "" {
		return
	}
	n := x.counts[[2]string{code, typ}]
	if code != x.defaultCode() && x.fallback[typ] {
		n += x.counts[[2]string{x.defaultCode(), typ}]
	}
	x.archive(base, n)
	// A language root without a homepage of its own carries the post list. When
	// language fallback lends a homepage instead, the extra purge is harmless.
	if typ == "post" && !x.homepage[code] {
		x.add(redirects.HomePath(code, x.refs))
	}
}

func (x *expansion) load(ctx context.Context) error {
	rows, err := x.q.Query(ctx, `SELECT code, url_prefix, is_default, active FROM languages ORDER BY is_default DESC, code`)
	if err != nil {
		return fmt.Errorf("load languages: %w", err)
	}
	x.langs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (language, error) {
		var l language
		err := row.Scan(&l.Code, &l.URLPrefix, &l.IsDefault, &l.active)
		return l, err
	})
	if err != nil {
		return fmt.Errorf("load languages: %w", err)
	}
	for _, l := range x.langs {
		x.refs = append(x.refs, l.Language)
	}
	rows, err = x.q.Query(ctx, `SELECT home_entry_id FROM site_language_settings WHERE home_entry_id IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("load home entries: %w", err)
	}
	homes, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("load home entries: %w", err)
	}
	x.homes = map[uuid.UUID]bool{}
	for _, id := range homes {
		x.homes[id] = true
	}
	rows, err = x.q.Query(ctx, `SELECT l.code, EXISTS (SELECT 1 FROM entries e
		WHERE e.lang = l.code AND e.status = 'published' AND e.type = ANY($1)
			AND (e.id = (SELECT s.home_entry_id FROM site_language_settings s WHERE s.lang = l.code)
				OR ($2 AND e.type = 'page' AND e.slug = 'home')))
		FROM languages l`, x.model.PageTypeKeys(), slices.Contains(x.model.PageTypeKeys(), "page"))
	if err != nil {
		return fmt.Errorf("load homepages: %w", err)
	}
	x.homepage = map[string]bool{}
	var code string
	var hasHomepage bool
	_, err = pgx.ForEachRow(rows, []any{&code, &hasHomepage}, func() error {
		x.homepage[code] = hasHomepage
		return nil
	})
	if err != nil {
		return fmt.Errorf("load homepages: %w", err)
	}
	rows, err = x.q.Query(ctx, `SELECT COALESCE(s.post_language_fallback, 'hide') = 'default', COALESCE(s.page_language_fallback, 'hide') = 'default'
		FROM (SELECT 1) one LEFT JOIN site_settings s ON true`)
	if err != nil {
		return fmt.Errorf("load language fallback: %w", err)
	}
	fallback, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) ([2]bool, error) {
		var f [2]bool
		err := row.Scan(&f[0], &f[1])
		return f, err
	})
	if err != nil {
		return fmt.Errorf("load language fallback: %w", err)
	}
	x.fallback = map[string]bool{"post": fallback[0], "page": fallback[1]}
	// Spans every language on purpose: archive page counts of each language.
	rows, err = x.q.Query(ctx, `SELECT lang, type, count(*) FROM entries WHERE status = 'published' GROUP BY lang, type`)
	if err != nil {
		return fmt.Errorf("count entries: %w", err)
	}
	x.counts = map[[2]string]int{}
	var lang, typ string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&lang, &typ, &n}, func() error {
		x.counts[[2]string{lang, typ}] = n
		return nil
	})
	if err != nil {
		return fmt.Errorf("count entries: %w", err)
	}
	return nil
}

// entries adds the pages of the given entries, of every entry in the given
// translation groups, of the published entries carrying the given terms, and
// of every published entry in langs, with the addresses other languages borrow
// them at and exact redirects from where they used to live.
func (x *expansion) entries(ctx context.Context, ids, groups, terms []uuid.UUID, langs []string) error {
	if len(ids) == 0 && len(groups) == 0 && len(terms) == 0 && len(langs) == 0 {
		return nil
	}
	borrowed := []string{}
	for _, code := range langs {
		if code != x.defaultCode() {
			for _, typ := range []string{"post", "page"} {
				if x.fallback[typ] && !slices.Contains(borrowed, typ) {
					borrowed = append(borrowed, typ)
				}
			}
		}
	}
	// Spans languages on purpose: translation groups and borrowed entries.
	rows, err := x.q.Query(ctx, `SELECT id, type, slug, lang FROM entries
		WHERE id = ANY($1) OR translation_group = ANY($2)
			OR (status = 'published' AND lang = ANY($3))
			OR (status = 'published' AND lang = $4 AND type = ANY($5))
			OR (status = 'published' AND EXISTS (SELECT 1 FROM entry_terms et JOIN terms t ON t.id = et.term_id
				WHERE et.entry_id = entries.id AND et.term_id = ANY($6) AND t.lang = entries.lang
					AND `+model.TermCounts("t.taxonomy", "entries.type", "$7")+`))
		ORDER BY lang, type, slug`, ids, groups, langs, x.defaultCode(), borrowed, terms, x.model.TaxonomyTypes())
	if err != nil {
		return fmt.Errorf("load entries: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var e entry
		err := row.Scan(&e.id, &e.typ, &e.slug, &e.lang)
		return e, err
	})
	if err != nil {
		return fmt.Errorf("load entries: %w", err)
	}
	for _, e := range list {
		x.page(redirects.EntryPathForModel(redirects.EntryRef{Type: e.typ, Slug: e.slug, Lang: e.lang}, x.refs, x.model))
		if x.homes[e.id] {
			x.page(redirects.HomePath(e.lang, x.refs))
		}
		if e.lang == x.defaultCode() && x.fallback[e.typ] {
			for _, other := range x.activeCodes() {
				x.page(redirects.EntryPathForModel(redirects.EntryRef{Type: e.typ, Slug: e.slug, Lang: other}, x.refs, x.model))
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err = x.q.Query(ctx, `SELECT source_path FROM redirects
		WHERE entry_id = ANY($1) AND match_kind = 'exact' ORDER BY source_path`, ids)
	if err != nil {
		return fmt.Errorf("load entry redirects: %w", err)
	}
	sources, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("load entry redirects: %w", err)
	}
	x.add(sources...)
	return nil
}

// media adds the file and resized-image URLs of the given media items and of
// the given storage keys. versions maps a key to the file versions that were
// removed or replaced, and a live item adds its current version, so the
// versioned copies the site links are purged with the unversioned ones.
func (x *expansion) media(ctx context.Context, ids []uuid.UUID, keys []string, versions map[string][]string) error {
	if len(ids) > 0 {
		rows, err := x.q.Query(ctx, `SELECT storage_key, left(sha256, 8) FROM media WHERE id = ANY($1) AND status = 'live' ORDER BY storage_key`, ids)
		if err != nil {
			return fmt.Errorf("load media keys: %w", err)
		}
		type live struct{ Key, Version string }
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[live])
		if err != nil {
			return fmt.Errorf("load media keys: %w", err)
		}
		for _, l := range found {
			keys = append(keys, l.Key)
			versions[l.Key] = append(versions[l.Key], l.Version)
		}
	}
	for _, key := range keys {
		x.add("/media/" + key)
		x.add(sitecache.ImagePaths("/media/"+key, versions[key]...)...)
		if x.mediaURL == nil {
			continue
		}
		public := x.mediaURL(key)
		if public == "" {
			continue
		}
		x.add(sitecache.ImagePaths(public, versions[key]...)...)
		// A media origin on another host is outside the CDN this purge reaches.
		if path, ok := strings.CutPrefix(public, x.base); ok && strings.HasPrefix(path, "/") {
			x.add(path)
		}
	}
	return nil
}

// page adds an entry address and its markdown mirror.
func (x *expansion) page(path string) {
	x.add(path, redirects.MarkdownMirrorPath(path))
}

// terms adds every archive page of the given terms and of every term in langs.
func (x *expansion) terms(ctx context.Context, ids []uuid.UUID, langs []string) error {
	if len(ids) == 0 && len(langs) == 0 {
		return nil
	}
	rows, err := x.q.Query(ctx, `SELECT t.taxonomy, t.slug, t.lang,
			(SELECT count(*) FROM entry_terms et JOIN entries e ON e.id = et.entry_id
				WHERE et.term_id = t.id AND e.status = 'published' AND `+model.TermCounts("t.taxonomy", "e.type", "$3")+`)
		FROM terms t WHERE t.id = ANY($1) OR t.lang = ANY($2)
		ORDER BY t.lang, t.taxonomy, t.slug`, ids, langs, x.model.TaxonomyTypes())
	if err != nil {
		return fmt.Errorf("load terms: %w", err)
	}
	var ref redirects.TermRef
	var n int
	_, err = pgx.ForEachRow(rows, []any{&ref.Taxonomy, &ref.Slug, &ref.Lang, &n}, func() error {
		if base := redirects.TermPathForModel(ref, x.refs, x.model); base != "" {
			x.archive(base, n)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("load terms: %w", err)
	}
	return nil
}
