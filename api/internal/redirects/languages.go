package redirects

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// addressMove is one public address a language change moves, owned by the
// entry or term served there, or by neither for a language home or blog index.
type addressMove struct {
	from, to        string
	entryID, termID *uuid.UUID
}

func urlPrefix(lang Language) string {
	if lang.IsDefault {
		return ""
	}
	return lang.URLPrefix
}

// RecordLanguageMoveTx records permanent redirects for every language active
// both before and after a change whose URL prefix differs: from its home, blog
// index, published entries and term archives to their new addresses. An old
// address the change hands to another language is left to that language.
// Redirects at addresses nothing served before are removed, since content now
// lives there, and redirects pointing at a moved address follow it.
func RecordLanguageMoveTx(ctx context.Context, tx pgx.Tx, before, after []Language) error {
	changed := []string{}
	for _, b := range before {
		for _, a := range after {
			if a.Code == b.Code && urlPrefix(a) != urlPrefix(b) {
				changed = append(changed, a.Code)
			}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	moves := []addressMove{}
	for _, code := range changed {
		home := EntryRef{Type: "page", Slug: "home", Lang: code}
		from, to := EntryPath(home, before), EntryPath(home, after)
		moves = append(moves, addressMove{from: from, to: to}, addressMove{from: from + "blog/", to: to + "blog/"})
	}

	rows, err := tx.Query(ctx, `SELECT id, type, slug, lang FROM entries
		WHERE status = 'published' AND lang = ANY($1) AND NOT (type = 'page' AND slug = 'home')`, changed)
	if err != nil {
		return err
	}
	var id uuid.UUID
	var e EntryRef
	_, err = pgx.ForEachRow(rows, []any{&id, &e.Type, &e.Slug, &e.Lang}, func() error {
		if !EntryPathReserved(e, before) {
			entryID := id
			moves = append(moves, addressMove{from: EntryPath(e, before), to: EntryPath(e, after), entryID: &entryID})
		}
		return nil
	})
	if err != nil {
		return err
	}

	rows, err = tx.Query(ctx, `SELECT id, taxonomy, slug, lang FROM terms WHERE lang = ANY($1)`, changed)
	if err != nil {
		return err
	}
	var t TermRef
	_, err = pgx.ForEachRow(rows, []any{&id, &t.Taxonomy, &t.Slug, &t.Lang}, func() error {
		termID := id
		moves = append(moves, addressMove{from: TermPath(t, before), to: TermPath(t, after), termID: &termID})
		return nil
	})
	if err != nil {
		return err
	}

	froms := map[string]bool{}
	tos := map[string]bool{}
	for _, m := range moves {
		froms[m.from] = true
		tos[m.to] = true
	}
	newlyServed := []string{}
	for to := range tos {
		if !froms[to] {
			newlyServed = append(newlyServed, to)
		}
	}
	b := &pgx.Batch{}
	b.Queue(`DELETE FROM redirects WHERE source_path = ANY($1)`, newlyServed)
	for _, m := range moves {
		if m.from == m.to || tos[m.from] {
			continue
		}
		b.Queue(`UPDATE redirects SET target = $2, updated_at = now() WHERE target = $1 AND source_path <> $2`, m.from, m.to)
		// As in RecordTermMoveTx, a row owned by something else at the old
		// address, or a pattern covering it, already decided what it serves.
		b.Queue(`INSERT INTO redirects (id, source_path, target, status, entry_id, term_id)
			SELECT $2::uuid, $1, $3, 301, $4::uuid, $5::uuid
			WHERE EXISTS (SELECT 1 FROM redirects WHERE source_path = $1)
				OR NOT EXISTS (SELECT 1 FROM redirects WHERE `+patternMatchesPath+`)
			ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
			WHERE redirects.entry_id = EXCLUDED.entry_id OR redirects.term_id = EXCLUDED.term_id`,
			m.from, uuid.New(), m.to, m.entryID, m.termID)
	}
	results := tx.SendBatch(ctx, b)
	for range b.Len() {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return err
		}
	}
	return results.Close()
}
