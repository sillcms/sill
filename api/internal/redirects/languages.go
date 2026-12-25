package redirects

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
)

// ContentTypePrefix reports whether prefix is the first path segment of a
// declared type's pages or a declared taxonomy's archives, such as "events" for
// /events/{slug}.
func ContentTypePrefix(prefix string) bool {
	return contentTypePrefix(prefix, declaredPathModel())
}

func contentTypePrefix(prefix string, m *model.Model) bool {
	return slices.ContainsFunc(m.Manifest().Types, func(t model.TypeDef) bool {
		return strings.HasPrefix(t.ListPath(), "/"+prefix+"/")
	}) || slices.ContainsFunc(m.Manifest().Taxonomies, func(t model.TaxonomyDef) bool {
		return strings.HasPrefix(t.URLPattern, "/"+prefix+"/")
	})
}

// ArchivePageSize must match PAGE_SIZE in web/src/lib/pagination.ts.
const ArchivePageSize = 10

// LockAddressesTx blocks language writes, which move every public address of a
// language, until tx ends; entry and term writes do not block each other. A
// write that can change a public entry or term address takes it before any row
// lock, so it and a language move each see the other's committed result.
func LockAddressesTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE languages IN SHARE MODE`)
	return err
}

// addressMove is one public address a language change moves, owned by the
// entry or term served there, or by neither for a language home or list page.
type addressMove struct {
	from, to        string
	entryID, termID *uuid.UUID
}

// MarkdownMirrorPath returns the markdown mirror of a page path, or "" when
// the path has none.
func MarkdownMirrorPath(path string) string {
	if path == "/" {
		return "/index.md"
	}
	// A page with slug "index" would share the home page's mirror.
	if path == "/index/" || !strings.HasSuffix(path, "/") || strings.HasSuffix(path, ".md") {
		return ""
	}
	return strings.TrimSuffix(path, "/") + ".md"
}

// MarkdownMirrorPage returns the page a markdown mirror path belongs to, the
// inverse of MarkdownMirrorPath, or "" for any other path.
func MarkdownMirrorPage(path string) string {
	if path == "/index.md" {
		return "/"
	}
	if !strings.HasSuffix(path, ".md") {
		return ""
	}
	base := strings.TrimSuffix(path, ".md")
	if base == "" || strings.HasSuffix(base, "/") {
		return ""
	}
	return base + "/"
}

// withMirror moves an entry or home address together with its markdown mirror.
func withMirror(m addressMove) []addressMove {
	from, to := MarkdownMirrorPath(m.from), MarkdownMirrorPath(m.to)
	if from == "" || to == "" {
		return []addressMove{m}
	}
	return []addressMove{m, {from: from, to: to, entryID: m.entryID}}
}

// homePath is the home of a language, which every address in it starts with, or
// "" when langs leaves the language out: an address without its prefix would be
// one of the default language's.
func homePath(code string, langs []Language) string {
	for _, l := range langs {
		if l.Code != code {
			continue
		}
		if prefix := urlPrefix(l); prefix != "" {
			return "/" + prefix + "/"
		}
		return "/"
	}
	return ""
}

func urlPrefix(lang Language) string {
	if lang.IsDefault {
		return ""
	}
	return lang.URLPrefix
}

// archiveMoves moves an archive's first page, its page/1/ alias and each later
// page its published entries fill.
func archiveMoves(from, to string, published int64, termID *uuid.UUID) []addressMove {
	moves := []addressMove{{from: from, to: to, termID: termID}, {from: from + "page/1/", to: to, termID: termID}}
	pages := (published + ArchivePageSize - 1) / ArchivePageSize
	for page := int64(2); page <= pages; page++ {
		suffix := fmt.Sprintf("page/%d/", page)
		moves = append(moves, addressMove{from: from + suffix, to: to + suffix, termID: termID})
	}
	return moves
}

// RecordLanguageMoveTx updates redirects for a change from the active
// languages before to those after. A language that starts serving a home no
// language served before drops redirects that would shadow it: at its home and
// list pages, and every entry or term redirect under its prefix. Every language
// active on both sides whose URL prefix differs gets permanent redirects from
// its old home, list pages, published entries and term archive pages to their
// new addresses, the markdown mirrors of the home and entries included. An old address the change hands to another language is left
// to that language, and so are the old home and list pages when another
// language now serves that home. Redirects at every address content moves to
// are removed, an address handed from one language to another included, and
// redirects pointing at a moved address follow it. A move that would still
// leave a redirect loop through a moved address fails with a ValidationError.
func RecordLanguageMoveTx(ctx context.Context, tx pgx.Tx, before, after []Language) error {
	return recordLanguageMoveTx(ctx, tx, before, after, declaredPathModel())
}

func recordLanguageMoveTx(ctx context.Context, tx pgx.Tx, before, after []Language, m *model.Model) error {
	b := &pgx.Batch{}
	oldHomes := map[string]bool{}
	for _, l := range before {
		oldHomes[homePath(l.Code, before)] = true
	}
	newHomes := map[string]string{}
	for _, l := range after {
		home := homePath(l.Code, after)
		newHomes[home] = l.Code
		if !oldHomes[home] {
			b.Queue(`DELETE FROM redirects WHERE source_path = $1 OR source_path = $2 OR source_path = ANY($3::text[])
				OR EXISTS (SELECT 1 FROM unnest($3::text[]) AS list(path) WHERE starts_with(source_path, list.path || 'page/'))
				OR (left(source_path, length($1)) = $1 AND (entry_id IS NOT NULL OR term_id IS NOT NULL))`,
				home, MarkdownMirrorPath(home), entryListPaths(l.Code, after, m))
		}
	}

	changed := []string{}
	for _, bl := range before {
		for _, al := range after {
			if al.Code == bl.Code && urlPrefix(al) != urlPrefix(bl) {
				changed = append(changed, al.Code)
			}
		}
	}
	var moves []addressMove
	if len(changed) > 0 {
		var err error
		if moves, err = languageMoves(ctx, tx, changed, before, after, newHomes, m); err != nil {
			return err
		}
		patterns, err := patternTableTx(ctx, tx)
		if err != nil {
			return err
		}
		rules, err := lockExactRulesTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := queueMoves(b, rules, patterns, moves); err != nil {
			return err
		}
	}
	if b.Len() == 0 {
		return nil
	}
	results := tx.SendBatch(ctx, b)
	for range b.Len() {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return err
		}
	}
	if err := results.Close(); err != nil {
		return err
	}
	return checkMovesLoopFree(ctx, tx, moves)
}

// checkMovesLoopFree rejects a redirect loop reachable from a moved address,
// which a redirect the move does not own could still close.
func checkMovesLoopFree(ctx context.Context, tx pgx.Tx, moves []addressMove) error {
	if len(moves) == 0 {
		return nil
	}
	list, err := listAll(ctx, tx)
	if err != nil {
		return err
	}
	t := NewTable(list)
	for _, m := range moves {
		for _, path := range []string{m.from, m.to} {
			if _, loop := t.Follow(path); loop {
				return ValidationError{Msg: fmt.Sprintf("the new addresses would make redirects loop at %s; change that redirect first", path)}
			}
		}
	}
	return nil
}

// listedCounts returns how many entries the list of each type and language in
// codes shows, keyed by type and language. Where the type falls back, that
// includes the default language's entries without a published translation, as
// content.Store.PublishedCounts and shownIn in web/src/lib/fallback.ts count
// them.
func listedCounts(ctx context.Context, tx pgx.Tx, codes []string, langs []Language) (map[[2]string]int64, error) {
	defaultLang := ""
	for _, l := range langs {
		if l.IsDefault {
			defaultLang = l.Code
		}
	}
	rows, err := tx.Query(ctx, `SELECT e.type, l.code, count(*)::bigint
		FROM unnest($1::text[]) AS l(code)
		JOIN entries e ON e.status = 'published' AND (e.lang = l.code OR (e.lang = $2 AND l.code <> $2
			AND EXISTS (SELECT 1 FROM site_settings s
				WHERE CASE e.type WHEN 'post' THEN s.post_language_fallback WHEN 'page' THEN s.page_language_fallback END = 'default')
			AND NOT EXISTS (SELECT 1 FROM entries t
				WHERE t.translation_group = e.translation_group AND t.lang = l.code AND t.status = 'published')))
		GROUP BY e.type, l.code`, codes, defaultLang)
	if err != nil {
		return nil, err
	}
	out := map[[2]string]int64{}
	var typ, lang string
	var count int64
	_, err = pgx.ForEachRow(rows, []any{&typ, &lang, &count}, func() error {
		out[[2]string{typ, lang}] = count
		return nil
	})
	return out, err
}

func languageMoves(ctx context.Context, tx pgx.Tx, changed []string, before, after []Language, newHomes map[string]string, m *model.Model) ([]addressMove, error) {
	// Counted with the languages after the move, so no redirect points at a
	// list page the move leaves empty.
	listed, err := listedCounts(ctx, tx, changed, after)
	if err != nil {
		return nil, err
	}
	moves := []addressMove{}
	for _, code := range changed {
		from, to := homePath(code, before), homePath(code, after)
		if owner, ok := newHomes[from]; ok && owner != code {
			continue
		}
		moves = append(moves, withMirror(addressMove{from: from, to: to})...)
		for _, t := range m.Manifest().Types {
			if list := EntryListPathForModel(t.Key, code, before, m); list != "" {
				moves = append(moves, archiveMoves(list, EntryListPathForModel(t.Key, code, after, m), listed[[2]string{t.Key, code}], nil)...)
			}
		}
	}

	rows, err := tx.Query(ctx, `SELECT id, type, slug, lang FROM entries
		WHERE status = 'published' AND lang = ANY($1) AND NOT (type = 'page' AND slug = 'home')`, changed)
	if err != nil {
		return nil, err
	}
	var id uuid.UUID
	var e EntryRef
	if _, err := pgx.ForEachRow(rows, []any{&id, &e.Type, &e.Slug, &e.Lang}, func() error {
		if from := EntryPathForModel(e, before, m); from != "" && !EntryPathReservedForModel(e, before, m) {
			entryID := id
			moves = append(moves, withMirror(addressMove{from: from, to: EntryPathForModel(e, after, m), entryID: &entryID})...)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	rows, err = tx.Query(ctx, `SELECT t.id, t.taxonomy, t.slug, t.lang,
			(SELECT count(*) FROM entry_terms et
				JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang AND e.type = ANY($2)
					AND `+model.TermCounts("t.taxonomy", "e.type", "$3")+`
				WHERE et.term_id = t.id)::bigint
		FROM terms t WHERE t.lang = ANY($1)`, changed, m.PageTypeKeys(), m.TaxonomyTypes())
	if err != nil {
		return nil, err
	}
	var t TermRef
	var count int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &t.Taxonomy, &t.Slug, &t.Lang, &count}, func() error {
		if from := TermPathForModel(t, before, m); from != "" {
			termID := id
			moves = append(moves, archiveMoves(from, TermPathForModel(t, after, m), count, &termID)...)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return moves, nil
}

func queueMoves(b *pgx.Batch, rules exactRules, patterns *Table, moves []addressMove) error {
	tos := map[string]bool{}
	served := []uuid.UUID{}
	for _, m := range moves {
		if !tos[m.to] {
			tos[m.to] = true
			for _, r := range rules.at(m.to) {
				served = append(served, r.id)
			}
		}
	}
	b.Queue(`DELETE FROM redirects WHERE id = ANY($1)`, served)
	for _, m := range moves {
		if m.from == m.to || tos[m.from] {
			continue
		}
		b.Queue(`UPDATE redirects SET target = $2, updated_at = now() WHERE target = $1 AND source_path <> $2`, m.from, m.to)
		// As in RecordTermMoveTx, a row owned by something else at the old
		// address, or a pattern covering it, already decided what it serves.
		if slices.ContainsFunc(rules.at(m.from), func(r exactRule) bool { return r.source != m.from }) {
			continue
		}
		_, _, shadowed := patterns.Lookup(m.from)
		id, err := db.NewID()
		if err != nil {
			return err
		}
		b.Queue(`INSERT INTO redirects (id, source_path, target, status, entry_id, term_id)
			SELECT $2::uuid, $1, $3, 301, $4::uuid, $5::uuid
			WHERE EXISTS (SELECT 1 FROM redirects WHERE source_path = $1) OR NOT $6::boolean
			ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
			WHERE redirects.entry_id = EXCLUDED.entry_id OR redirects.term_id = EXCLUDED.term_id`,
			m.from, id, m.to, m.entryID, m.termID, shadowed)
	}
	return nil
}
