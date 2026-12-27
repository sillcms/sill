package content

import (
	"context"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// States of a link beside the status of the entry it leads to.
const (
	LinkDeleted = "deleted"
	// LinkNotPublic stands for the status of an entry visitors cannot open and
	// the reader may not open either.
	LinkNotPublic = "not_public"
	// LinkNoEntry is a site path without an entry: a list, a term archive, a
	// file or nothing at all.
	LinkNoEntry  = "no_entry"
	LinkExternal = "external"
)

// LinkReader is who reads an entry's links. AuthorID, when set, limits the
// titles shown to that user's entries, and Menus is set for a reader who may
// open menus. A link to SiteURL counts as a link to the path on this site.
type LinkReader struct {
	AuthorID *uuid.UUID
	Menus    bool
	SiteURL  string
}

// EntryLink is one link of an entry. Field is "body" or the custom field that
// holds the link, and Block the index in the body of the block it is in. State
// is the status of the entry the link leads to, or one of the Link constants.
// Path is that entry's address, its last one when it is deleted.
type EntryLink struct {
	Field     string     `json:"field,omitempty"`
	Block     *int       `json:"block,omitempty"`
	Href      string     `json:"href,omitempty"`
	Text      string     `json:"text,omitempty"`
	State     string     `json:"state"`
	Path      string     `json:"path,omitempty"`
	EntryID   *uuid.UUID `json:"entry_id,omitempty"`
	Title     string     `json:"title,omitempty"`
	Type      string     `json:"type,omitempty"`
	Lang      string     `json:"lang,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	// Restricted is set, and what names the entry left out, for one the reader
	// may not open.
	Restricted bool `json:"restricted,omitempty"`
}

// EntryLinkPage is one page of an entry's links. Complete is false until every
// entry saved before the index existed is in it.
type EntryLinkPage struct {
	Data     []EntryLink `json:"data"`
	Total    int         `json:"total"`
	Complete bool        `json:"complete"`
}

// Kinds of a Reference.
const (
	ReferenceEntry = "entry"
	ReferenceMenu  = "menu"
)

// Reference is an entry or a menu that links to an entry. DraftOnly is set for
// an entry whose link is only in its unpublished changes.
type Reference struct {
	Kind      string    `json:"kind"`
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Lang      string    `json:"lang"`
	Type      string    `json:"type,omitempty"`
	Status    string    `json:"status,omitempty"`
	Location  string    `json:"location,omitempty"`
	DraftOnly bool      `json:"draft_only,omitempty"`
}

// ReferencePage is one page of what links to an entry. Total counts what the
// reader may open, and RestrictedEntries and RestrictedMenus the rest.
type ReferencePage struct {
	Data              []Reference `json:"data"`
	Total             int         `json:"total"`
	RestrictedEntries int         `json:"restricted_entries"`
	RestrictedMenus   int         `json:"restricted_menus"`
	Complete          bool        `json:"complete"`
}

// MaxLinkHref is how many characters a link address in an entry can have.
const MaxLinkHref = 2048

// maxLinkPath is how many characters the path of a link to this site can have,
// without its query, for the lists to look up where it leads. Every entry has a
// far shorter address.
const maxLinkPath = MaxLinkHref

func overMaxLinkPath(path string) bool { return utf8.RuneCountInString(path) > maxLinkPath }

// linkSite turns link keys, the entry_link_key values, into paths on this site.
type linkSite struct{ prefix string }

func newLinkSite(siteURL string) linkSite {
	u, err := url.Parse(siteURL)
	if err != nil || u.Host == "" {
		return linkSite{}
	}
	return linkSite{prefix: "//" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")}
}

// path returns the site path key leads to, or "" and false for another host.
func (l linkSite) path(key string) (string, bool) {
	if !strings.HasPrefix(key, "//") {
		return key, key != ""
	}
	rest, ok := strings.CutPrefix(key, l.prefix)
	if !ok || l.prefix == "" || !strings.HasPrefix(rest, "/") {
		return "", false
	}
	return rest, true
}

// linkPath returns the path of the page a visitor of a site path ends on. The
// front door redirects to the path with its slashes joined, where a browser
// resolves a ".." that was part of a segment with an escaped slash, as in
// "%2F..", and it can then leave out a tab that a malformed escape kept. A path
// that is escaped twice has no page, so nothing is joined there.
func linkPath(path string) string {
	for {
		page := redirects.PagePath(path)
		clean := redirects.CleanPath(page)
		if clean == page || redirects.EscapedTwice(page) {
			return page
		}
		path = clean
	}
}

// hrefPath is path for the target of a redirect, which has no key.
func (l linkSite) hrefPath(href string) (string, bool) {
	// A browser reads a backslash as a slash.
	u, err := url.Parse(strings.ReplaceAll(href, `\`, "/"))
	if err != nil {
		return "", false
	}
	path := "/" + strings.TrimPrefix(u.EscapedPath(), "/")
	switch {
	case u.Host != "":
		return l.path("//" + strings.ToLower(u.Host) + path)
	case strings.HasPrefix(href, "/"):
		return path, true
	}
	return "", false
}

// linkTarget is the entry a link leads to. Public is set for one that visitors
// can open, and DeletedAt for a deleted one, which has no title or status.
type linkTarget struct {
	ID        uuid.UUID
	Ref       redirects.EntryRef
	Title     string
	Status    string
	AuthorID  *uuid.UUID
	Public    bool
	DeletedAt *time.Time
}

const (
	liveTargetCols = `entries.id, entries.type, entries.slug, entries.lang, entries.title, entries.status, entries.author_id, ` + redirects.IsHomepage + `,
		entries.status = 'published' AND EXISTS (SELECT 1 FROM languages WHERE code = entries.lang AND active), NULL::timestamptz`
	deletedTargetCols = `d.entry_id, d.type, d.slug, d.lang, '', '` + LinkDeleted + `', d.author_id, false, false, d.deleted_at`
)

// collectTargets adds the rows of a query for a key and target columns to out.
func collectTargets[K comparable](out map[K]linkTarget, rows pgx.Rows, err error) error {
	if err != nil {
		return err
	}
	var key K
	var t linkTarget
	_, err = pgx.ForEachRow(rows, []any{&key, &t.ID, &t.Ref.Type, &t.Ref.Slug, &t.Ref.Lang, &t.Title, &t.Status, &t.AuthorID, &t.Ref.Homepage, &t.Public, &t.DeletedAt},
		func() error { out[key] = t; return nil })
	return err
}

// targetsByID returns the entries with these ids, live or deleted.
func (s *Store) targetsByID(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]linkTarget, error) {
	out := map[uuid.UUID]linkTarget{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT d.entry_id, `+deletedTargetCols+` FROM deleted_entries d
		WHERE d.entry_id = ANY($1) AND NOT EXISTS (SELECT 1 FROM entries WHERE id = d.entry_id)
		UNION ALL SELECT entries.id, `+liveTargetCols+` FROM entries WHERE entries.id = ANY($1)`, ids)
	return out, collectTargets(out, rows, err)
}

// linkRead runs one query and hands its rows to read.
type linkRead func(read func(pgx.Rows, error) error, sql string, args ...any) error

// reads runs each query on its own, with no limit but ctx's.
func (s *Store) reads(ctx context.Context) linkRead {
	return func(read func(pgx.Rows, error) error, sql string, args ...any) error {
		return read(s.pool.Query(ctx, sql, args...))
	}
}

// readsWithin is reads for queries that have limit between them: each gets
// what is left of it, and one past that is db.ErrTimeout.
func (s *Store) readsWithin(ctx context.Context, limit time.Duration) linkRead {
	deadline := time.Now().Add(limit)
	return func(read func(pgx.Rows, error) error, sql string, args ...any) error {
		left := time.Until(deadline)
		// PostgreSQL counts whole milliseconds and reads a timeout of 0 as none.
		if left < time.Millisecond {
			return db.ErrTimeout
		}
		_, err := db.ReadWithin(ctx, s.pool, left, func(rows pgx.Rows, err error) (struct{}, error) {
			return struct{}{}, read(rows, err)
		}, sql, args...)
		return err
	}
}

// entriesAt returns the entry whose own address is each site path, in any
// spelling the front door reads as that address, or else the one last deleted
// there. The root of a language belongs to the published entry
// its settings choose as homepage.
func (s *Store) entriesAt(read linkRead, paths []string, langs []redirects.Language) (map[string]linkTarget, error) {
	// Many links, in many spellings, can lead to one address, so each address is
	// looked up once.
	spellings := map[string][]string{}
	for _, p := range paths {
		page := linkPath(p)
		spellings[page] = append(spellings[page], p)
	}
	var at, types, codes, slugs []string
	for page := range spellings {
		if ref, ok := redirects.EntryRefAtPathForModel(page, langs, s.model); ok {
			at, types, codes, slugs = append(at, page), append(types, ref.Type), append(codes, ref.Lang), append(slugs, ref.Slug)
		}
	}
	out := map[string]linkTarget{}
	if len(at) == 0 {
		return out, nil
	}
	const addresses = `unnest($1::text[], $2::text[], $3::text[], $4::text[]) AS r (path, type, lang, slug)`
	collect := func(rows pgx.Rows, err error) error { return collectTargets(out, rows, err) }
	if err := read(collect, `SELECT DISTINCT ON (r.path) r.path, `+deletedTargetCols+` FROM `+addresses+`
		JOIN deleted_entries d ON d.type = r.type AND d.lang = r.lang AND d.slug = r.slug
		ORDER BY r.path, d.deleted_at DESC`, at, types, codes, slugs); err != nil {
		return nil, err
	}
	if err := read(collect, `SELECT r.path, `+liveTargetCols+` FROM `+addresses+`
		JOIN entries ON entries.id = COALESCE(
			(SELECT h.id FROM site_language_settings s JOIN languages l ON l.code = s.lang AND l.active
				JOIN entries h ON h.id = s.home_entry_id AND h.status = 'published'
				WHERE r.type = 'page' AND r.slug = 'home' AND s.lang = r.lang),
			(SELECT o.id FROM entries o WHERE o.type = r.type AND o.lang = r.lang AND o.slug = r.slug))`, at, types, codes, slugs); err != nil {
		return nil, err
	}
	bySpelling := map[string]linkTarget{}
	for page, t := range out {
		for _, p := range spellings[page] {
			bySpelling[p] = t
		}
	}
	return bySpelling, nil
}

// targetsAt returns the entry a link to each site path leads to, by its own
// address or through one redirect. A path that leads to none is missing.
func (s *Store) targetsAt(read linkRead, site linkSite, rules *redirects.Table, paths []string, langs []redirects.Language) (map[string]linkTarget, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out, err := s.entriesAt(read, paths, langs)
	if err != nil {
		return nil, err
	}
	moved := map[string]string{}
	for _, p := range paths {
		rule, target, ok := rules.Once(p)
		if !ok || rule.OnlyWhenMissing && out[p].Status == "published" {
			continue
		}
		dest, local := site.hrefPath(target)
		switch {
		case !rule.SendsLocation():
			// The rule says the page is gone; only a deletion date adds to that.
			if out[p].DeletedAt == nil {
				delete(out, p)
			}
		case local:
			moved[p] = dest
		default:
			delete(out, p)
		}
	}
	if len(moved) == 0 {
		return out, nil
	}
	there, err := s.entriesAt(read, slices.Collect(maps.Values(moved)), langs)
	if err != nil {
		return nil, err
	}
	for from, to := range moved {
		if t, ok := there[to]; ok {
			out[from] = t
		} else {
			delete(out, from)
		}
	}
	return out, nil
}

// EntryLinks lists the links of e, as GetForEdit returned it: those in its body
// in reading order, then those in its reference and URL fields. For a published
// entry with a working draft they are the draft's.
func (s *Store) EntryLinks(ctx context.Context, e Entry, r LinkReader, limit, offset int) (EntryLinkPage, error) {
	page := EntryLinkPage{Data: []EntryLink{}}
	var err error
	if page.Complete, err = linksIndexed(s.reads(ctx)); err != nil {
		return page, err
	}
	var inBody int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM entry_links WHERE entry_id = $1 AND in_draft = $2`, e.ID, e.HasDraft).Scan(&inBody); err != nil {
		return page, err
	}
	site := newLinkSite(r.SiteURL)
	// A longer key is cut one character past the limit, which shows it is over.
	rows, err := s.pool.Query(ctx, `SELECT block, href, left(key, $5), link_text FROM entry_links
		WHERE entry_id = $1 AND in_draft = $2 ORDER BY position LIMIT $3 OFFSET $4`, e.ID, e.HasDraft, limit, offset, len(site.prefix)+maxLinkPath+1)
	if err != nil {
		return page, err
	}
	// The site path of each link, where it has one.
	var paths []string
	var block int
	var href, text string
	var key *string
	if _, err := pgx.ForEachRow(rows, []any{&block, &href, &key, &text}, func() error {
		path := ""
		if key != nil {
			path, _ = site.path(*key)
		}
		at := block
		page.Data, paths = append(page.Data, EntryLink{Field: "body", Block: &at, Href: href, Text: text}), append(paths, path)
		return nil
	}); err != nil {
		return page, err
	}
	inFields := s.fieldLinks(e)
	page.Total = inBody + len(inFields)
	from := min(max(offset-inBody, 0), len(inFields))
	inFields = inFields[from:min(from+limit-len(page.Data), len(inFields))]
	hrefs := make([]string, len(inFields))
	for i, l := range inFields {
		hrefs[i] = l.Href
	}
	fieldPaths, err := s.pathsOf(ctx, site, hrefs)
	if err != nil {
		return page, err
	}
	page.Data, paths = append(page.Data, inFields...), append(paths, fieldPaths...)
	return page, s.resolveLinks(ctx, page.Data, paths, site, r)
}

// pathsOf returns the site path of each address, or "" for one that has none. It
// takes them from the key the index has for the address, so that an address
// leads to the same place, and is as long, wherever it is saved.
func (s *Store) pathsOf(ctx context.Context, site linkSite, hrefs []string) ([]string, error) {
	if len(hrefs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(entry_link_key(href), '') FROM unnest($1::text[]) WITH ORDINALITY AS a (href, n) ORDER BY n`, hrefs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var key string
		err := row.Scan(&key)
		path, _ := site.path(key)
		return path, err
	})
}

// LinkTo returns the link a body would have with the address href in it, for an
// address that need not be saved. It has no Field, Block or Text. href is UTF-8
// without NUL characters, as all text in a body is.
func (s *Store) LinkTo(ctx context.Context, href string, r LinkReader) (EntryLink, error) {
	site := newLinkSite(r.SiteURL)
	paths, err := s.pathsOf(ctx, site, []string{href})
	if err != nil {
		return EntryLink{}, err
	}
	links := []EntryLink{{Href: href}}
	err = s.resolveLinks(ctx, links, paths, site, r)
	return links[0], err
}

// fieldLinks lists the links in e's custom fields in the order its type
// declares them: the entries in reference fields and the addresses in URL
// fields.
func (s *Store) fieldLinks(e Entry) []EntryLink {
	t, _ := s.model.Type(e.Type)
	values, err := model.ParseValues(e.fields)
	if err != nil {
		return nil
	}
	var out []EntryLink
	for _, f := range t.Fields {
		switch f.Kind {
		case model.KindReference:
			for _, id := range f.IDs(values) {
				out = append(out, EntryLink{Field: f.Key, EntryID: &id})
			}
		case model.KindURL:
			if href := f.URL(values); href != "" {
				out = append(out, EntryLink{Field: f.Key, Href: href})
			}
		}
	}
	return out
}

// resolveLinks fills in where links lead. paths holds the site path of each,
// empty for a link to another site or to an entry by id. One over maxLinkPath
// leads to no entry.
func (s *Store) resolveLinks(ctx context.Context, links []EntryLink, paths []string, site linkSite, r LinkReader) error {
	langs, err := redirects.AllLanguages(ctx, s.pool)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, l := range links {
		if l.EntryID != nil {
			ids = append(ids, *l.EntryID)
		}
	}
	byID, err := s.targetsByID(ctx, ids)
	if err != nil {
		return err
	}
	rules, err := redirects.Rules(ctx, s.pool)
	if err != nil {
		return err
	}
	byPath, err := s.targetsAt(s.reads(ctx), site, rules, slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return p == "" || overMaxLinkPath(p) }), langs)
	if err != nil {
		return err
	}
	for i := range links {
		l := &links[i]
		var t linkTarget
		var found bool
		switch {
		case l.EntryID != nil:
			t, found = byID[*l.EntryID]
			l.State = LinkDeleted
		case paths[i] != "":
			t, found = byPath[paths[i]]
			l.State = LinkNoEntry
		default:
			l.State = LinkExternal
		}
		if !found {
			continue
		}
		l.State, l.DeletedAt = t.Status, t.DeletedAt
		path := redirects.EntryPathForModel(t.Ref, langs, s.model)
		if r.AuthorID != nil && (t.AuthorID == nil || *t.AuthorID != *r.AuthorID) {
			if t.DeletedAt != nil && l.EntryID == nil {
				// Trying an address must not tell that a draft was once there.
				l.State, l.DeletedAt = LinkNoEntry, nil
				continue
			}
			l.Restricted = true
			switch {
			case t.Public:
				// Visitors can tell a published page from one that is not there.
				l.Path = path
			case t.DeletedAt == nil:
				l.State = LinkNotPublic
			}
			continue
		}
		l.EntryID, l.Title, l.Type, l.Lang, l.Path = &t.ID, t.Title, t.Ref.Type, t.Ref.Lang, path
	}
	return nil
}

// fieldLookup names custom fields to look for a link in: keys[i] of types[i] is
// a field's own key, current[i], or an older one, which counts while the field
// holds nothing under its own.
type fieldLookup struct{ types, keys, current []string }

func (l *fieldLookup) add(typ string, f model.FieldDef) {
	for _, key := range append([]string{f.Key}, f.Was...) {
		l.types, l.keys, l.current = append(l.types, typ), append(l.keys, key), append(l.current, f.Key)
	}
}

// versionsSQL has a row for each entry and for each working draft.
const versionsSQL = `(SELECT id AS entry_id, false AS in_draft, type, fields FROM entries
	UNION ALL SELECT entry_id, true, type, fields FROM entry_drafts) v`

// urlFieldsSQL has the key of the address in each URL field, for the types,
// keys and current keys in the parameters it names.
const urlFieldsSQL = `SELECT v.entry_id, v.in_draft, entry_link_key(v.fields->>u.key) AS key
	FROM unnest($1::text[], $2::text[], $3::text[]) AS u (type, key, current)
	JOIN ` + versionsSQL + ` ON v.type = u.type AND (u.key = u.current OR NOT v.fields ? u.current)`

// referencesSQL finds what links to entry $7: the entries in $1, by address in
// their working draft where $2 is true, the menus in $3 and the reference fields
// in $4 to $6. $8 says whether the reader may open menus, and $9 is
// LinkReader.AuthorID. With OFFSET 0, PostgreSQL finds what links once and looks
// each entry up. With old statistics, it can expect a plain join to be of few
// rows and find what links again for every entry of the site.
// Entries in the trash are left out: their links are not on the site, nor will
// they be unless someone restores the entry.
const referencesSQL = `WITH linking AS (
		SELECT entry_id, bool_and(in_draft) AS draft_only FROM (
			SELECT entry_id, in_draft FROM unnest($1::uuid[], $2::boolean[]) AS a (entry_id, in_draft)
			UNION ALL
			SELECT v.entry_id, v.in_draft
			FROM unnest($4::text[], $5::text[], $6::text[]) AS f (type, key, current)
			JOIN ` + versionsSQL + ` ON v.type = f.type AND (f.key = f.current OR NOT v.fields ? f.current)
				AND (v.fields @> jsonb_build_object(f.key, $7::uuid) OR v.fields @> jsonb_build_object(f.key, jsonb_build_array($7::uuid)))
		) l GROUP BY entry_id
	), found AS (
		SELECT '` + ReferenceEntry + `' AS kind, e.id, e.title, e.lang, e.type, e.status, '' AS location,
			l.draft_only, $9::uuid IS NULL OR e.author_id IS NOT DISTINCT FROM $9 AS visible
		FROM linking l CROSS JOIN LATERAL (SELECT * FROM entries WHERE id = l.entry_id OFFSET 0) e
		WHERE e.id <> $7 AND e.status <> 'trash'
		UNION ALL
		SELECT '` + ReferenceMenu + `', m.id, m.name, m.lang, '', '', m.location, false, $8::boolean
		FROM menus m WHERE m.id = ANY($3) OR EXISTS (SELECT 1 FROM menu_items i WHERE i.menu_id = m.id AND i.entry_id = $7)
	) `

// EntryReferences lists the menus and then the entries that link to e, the live
// entry: by its address, through one redirect or with a reference field. The
// entry's links to itself do not count. All the reads share one ListTimeout,
// and running past it is db.ErrTimeout.
func (s *Store) EntryReferences(ctx context.Context, e Entry, r LinkReader, limit, offset int) (ReferencePage, error) {
	page := ReferencePage{Data: []Reference{}}
	var err error
	read := s.readsWithin(ctx, ListTimeout)
	if page.Complete, err = linksIndexed(read); err != nil {
		return page, err
	}
	var urls, refs fieldLookup
	for _, t := range s.model.Manifest().Types {
		for _, f := range t.Fields {
			switch f.Kind {
			case model.KindURL:
				urls.add(t.Key, f)
			case model.KindReference:
				refs.add(t.Key, f)
			}
		}
	}
	by, err := s.linkedFrom(read, e, newLinkSite(r.SiteURL), urls)
	if err != nil {
		return page, err
	}
	args := []any{by.entries, by.inDraft, by.menus, refs.types, refs.keys, refs.current, e.ID, r.Menus, r.AuthorID}
	if err := read(func(rows pgx.Rows, err error) error {
		if err != nil {
			return err
		}
		_, err = pgx.ForEachRow(rows, []any{&page.Total, &page.RestrictedEntries, &page.RestrictedMenus}, func() error { return nil })
		return err
	}, referencesSQL+`SELECT count(*) FILTER (WHERE visible),
			count(*) FILTER (WHERE NOT visible AND kind = '`+ReferenceEntry+`'), count(*) FILTER (WHERE NOT visible AND kind = '`+ReferenceMenu+`')
		FROM found`, args...); err != nil {
		return page, err
	}
	var list []Reference
	if err := read(func(rows pgx.Rows, err error) error {
		if err != nil {
			return err
		}
		list, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Reference])
		return err
	}, referencesSQL+`SELECT kind, id, title, lang, type, status, location, draft_only
		FROM found WHERE visible ORDER BY kind DESC, title, id LIMIT $10 OFFSET $11`, append(args, limit, offset)...); err != nil {
		return page, err
	}
	page.Data = append(page.Data, list...)
	return page, nil
}

// linkSource is an entry's live version, its working draft or a menu.
type linkSource struct {
	id            uuid.UUID
	menu, inDraft bool
}

// linkSources lists what holds a link. inDraft[i] says whether entries[i] is an
// entry's working draft.
type linkSources struct {
	entries, menus []uuid.UUID
	inDraft        []bool
}

// linkWay is what decides which entry a link leads to: the page it names, and the
// redirect rule for it with the target it is sent to. page is empty where the rule
// applies whether or not there is such a page.
type linkWay struct{ page, rule, target string }

// linkedFrom returns what links to e by address. It picks the links that can
// lead to e, by e's address and the redirects, and follows one of each linkWay,
// so a link counts here exactly when EntryLinks shows that it leads to e. A site
// can have very many long addresses, so each is read once, and only one of each
// linkWay is kept.
func (s *Store) linkedFrom(read linkRead, e Entry, site linkSite, urls fieldLookup) (linkSources, error) {
	var out linkSources
	var langs []redirects.Language
	if err := read(func(rows pgx.Rows, err error) error {
		langs, err = redirects.ReadLanguages(rows, err)
		return err
	}, redirects.AllLanguagesSQL); err != nil {
		return out, err
	}
	own := redirects.EntryPathForModel(redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang}, langs, s.model)
	if own == "" {
		return out, nil
	}
	// Any entry can be its language's homepage.
	home := redirects.HomePath(e.Lang, langs)
	isHere := func(page string) bool {
		page = strings.TrimSuffix(page, "/") + "/"
		return page == own || page == home
	}
	var rules *redirects.Table
	if err := read(func(rows pgx.Rows, err error) error {
		rules, err = redirects.ReadRules(rows, err)
		return err
	}, redirects.RulesSQL); err != nil {
		return out, err
	}
	type links struct {
		path string
		from map[linkSource]bool
	}
	ways := map[linkWay]links{}
	var key string
	var from linkSource
	collect := func() error {
		path, ok := site.path(key)
		if !ok {
			return nil
		}
		way := linkWay{page: linkPath(path)}
		can := isHere(way.page)
		if rule, target, ok := rules.Once(path); ok {
			if !can {
				dest, local := site.hrefPath(target)
				can = local && isHere(linkPath(dest))
			}
			way.rule, way.target = rule.SourcePath, target
			if !rule.OnlyWhenMissing {
				way.page = ""
			}
		}
		if !can {
			return nil
		}
		if _, ok := ways[way]; !ok {
			ways[way] = links{path, map[linkSource]bool{}}
		}
		ways[way].from[from] = true
		return nil
	}
	if err := read(func(rows pgx.Rows, err error) error {
		if err != nil {
			return err
		}
		_, err = pgx.ForEachRow(rows, []any{&key, &from.id, &from.menu, &from.inDraft}, collect)
		return err
	}, `SELECT key, id, menu, in_draft FROM (
			SELECT key, entry_id AS id, false AS menu, in_draft FROM entry_links
			UNION ALL SELECT key, entry_id, false, in_draft FROM (`+urlFieldsSQL+`) addresses
			UNION ALL SELECT entry_link_key(url), menu_id, true, false FROM menu_items WHERE kind = 'url'
		) k WHERE (left(key, 2) <> '//' OR starts_with(key, $4))
			AND length(key) - CASE WHEN left(key, 2) = '//' THEN length($4) ELSE 0 END <= $5`,
		urls.types, urls.keys, urls.current, site.prefix, maxLinkPath); err != nil {
		return out, err
	}
	var paths []string
	for _, l := range ways {
		paths = append(paths, l.path)
	}
	targets, err := s.targetsAt(read, site, rules, paths, langs)
	if err != nil {
		return out, err
	}
	all := map[linkSource]bool{}
	for _, l := range ways {
		if t, ok := targets[l.path]; ok && t.ID == e.ID && t.DeletedAt == nil {
			maps.Copy(all, l.from)
		}
	}
	for l := range all {
		if l.menu {
			out.menus = append(out.menus, l.id)
		} else {
			out.entries, out.inDraft = append(out.entries, l.id), append(out.inDraft, l.inDraft)
		}
	}
	return out, nil
}
