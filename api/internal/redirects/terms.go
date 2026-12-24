package redirects

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
)

// TermRef is the part of a term that determines its archive URL.
type TermRef struct {
	Taxonomy string
	Slug     string
	Lang     string
}

// TermPath is the Go equivalent of web/src/lib/paths.ts termPath for the content
// model compiled into this server.
func TermPath(t TermRef, langs []Language) string {
	return TermPathForModel(t, langs, declaredPathModel())
}

// TermPathForModel is TermPath for a model a test or store was given. A term of
// a taxonomy that is not declared, or has no archives, has no address: "". Nor
// has a term in a language langs leaves out.
func TermPathForModel(t TermRef, langs []Language, m *model.Model) string {
	taxonomy, _ := m.Taxonomy(t.Taxonomy)
	path, home := taxonomy.TermPath(t.Slug), homePath(t.Lang, langs)
	if path == "" || home == "" {
		return ""
	}
	return home + strings.TrimPrefix(path, "/")
}

// DeletedTermTarget is where the archive address of a deleted term leads: the
// blog index of its language for a category or tag, and for another taxonomy
// the list page of the first type it covers that has one, else the language's
// home page.
func DeletedTermTarget(t TermRef, langs []Language, m *model.Model) string {
	if t.Taxonomy == "category" || t.Taxonomy == "tag" {
		return BlogPath(t.Lang, langs)
	}
	taxonomy, _ := m.Taxonomy(t.Taxonomy)
	for _, typ := range taxonomy.Types {
		if list := EntryListPathForModel(typ, t.Lang, langs, m); list != "" {
			return list
		}
	}
	return homePath(t.Lang, langs)
}

// AllLanguages returns every configured language, active or not. Redirects,
// reserved addresses, webhooks and menus are derived from it, because a term or
// entry in an inactive language still has its own prefix and never lived at the
// default language's address.
func AllLanguages(ctx context.Context, q Querier) ([]Language, error) {
	rows, err := q.Query(ctx, `SELECT code, url_prefix, is_default FROM languages`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Language, error) {
		var lang Language
		err := row.Scan(&lang.Code, &lang.URLPrefix, &lang.IsDefault)
		return lang, err
	})
}

// RecordTermMoveTx records a permanent redirect from one term archive address
// to another, owned by termID. It follows RecordEntryMoveTx: without
// manageRedirects it changes only redirects termID owns, and a redirect anyone
// else owns at the new address fails with a ValidationError. A pattern matching
// the new address fails it even with manageRedirects, because removing the
// pattern would change every other address it covers. It reports whether a
// redirect from the old address now points at the new one.
func RecordTermMoveTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, from, to string, manageRedirects bool) (bool, error) {
	if from == to {
		return false, nil
	}
	patterns, err := patternTableTx(ctx, tx)
	if err != nil {
		return false, err
	}
	if err := freeTermAddressTx(ctx, tx, patterns, termID, to, manageRedirects); err != nil {
		return false, err
	}
	return redirectTermAddressTx(ctx, tx, patterns, termID, from, to, manageRedirects)
}

// RecordTermArrivalTx frees the archive address `to` for termID, which comes
// from a taxonomy without archives and so has no old address to redirect. It
// refuses what RecordTermMoveTx refuses, at the archive's first page and at
// each later page termID's earlier moves left a redirect at, and removes those
// redirects.
func RecordTermArrivalTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, to string, manageRedirects bool) error {
	patterns, err := patternTableTx(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT source_path FROM redirects WHERE term_id = $1 AND starts_with(source_path, $2)
		ORDER BY source_path`, termID, to+"page/")
	if err != nil {
		return err
	}
	pages, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, address := range append([]string{to}, pages...) {
		if err := freeTermAddressTx(ctx, tx, patterns, termID, address, manageRedirects); err != nil {
			return err
		}
	}
	return nil
}

// freeTermAddressTx removes the redirect at `to`, which would hide the archive
// termID is about to have there, or returns a ValidationError when the caller
// may not remove it.
func freeTermAddressTx(ctx context.Context, tx pgx.Tx, patterns *Table, termID uuid.UUID, to string, manageRedirects bool) error {
	// The front door serves a matching pattern before the archive, so the move
	// would leave the archive unreachable.
	if _, _, shadowed := patterns.Lookup(to); shadowed {
		return ValidationError{Msg: "a redirect pattern covers this address; change the pattern first", Field: "slug"}
	}
	var owner *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT term_id FROM redirects WHERE source_path = $1 FOR UPDATE`, to).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !manageRedirects && (owner == nil || *owner != termID) {
		return ValidationError{Msg: "a managed redirect uses this address; ask an editor to remove it first", Field: "slug"}
	}
	_, err = tx.Exec(ctx, `DELETE FROM redirects WHERE source_path = $1`, to)
	return err
}

// RecordTermDeleteTx records a permanent redirect from the archive address of
// termID, which is about to be deleted, to `to`. It changes the redirects at
// the old address that RecordTermMoveTx would, but leaves those at `to` alone:
// the term never served that address. Because `to` can already lead elsewhere
// through other redirects, it skips each redirect it would write that would
// close a loop, rather than failing the delete. It removes a redirect to the
// old address whose source would match `to`, instead of pointing it at
// itself. It reports whether a redirect from the old address now points at
// `to`.
func RecordTermDeleteTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, from, to string, manageRedirects bool) (bool, error) {
	if from == to {
		return false, nil
	}
	// Blocks other redirect writers, as a redirect save does, so the loop
	// check below sees every rule that will exist when tx commits.
	if _, err := tx.Exec(ctx, `LOCK TABLE redirects IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return false, err
	}
	type rule struct {
		Redirect
		termID *uuid.UUID
	}
	rows, err := tx.Query(ctx, `SELECT id, source_path, target, status, term_id FROM redirects`)
	if err != nil {
		return false, err
	}
	rules, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rule, error) {
		var r rule
		err := row.Scan(&r.ID, &r.SourcePath, &r.Target, &r.Status, &r.termID)
		return r, err
	})
	if err != nil {
		return false, err
	}

	// planned maps the source of each redirect this delete would write to its
	// id, uuid.Nil for the new row at from.
	planned := map[string]uuid.UUID{}
	var atFrom *rule
	var dropped []uuid.UUID
	list := make([]Redirect, 0, len(rules))
	for i, r := range rules {
		// A 410 or 451 rule sends no Location, so its target is never followed.
		rewrite := r.Target == from && sendsLocation(r.Status) &&
			(manageRedirects || r.termID != nil && *r.termID == termID)
		p, parsed := parseSource(r.SourcePath)
		switch {
		case r.SourcePath == from:
			atFrom = &rules[i]
		case rewrite && parsed && targetMatchedBySource(p, to):
			// Its source would match its new target. The front door skips such
			// a rule, but the static export would still write it out as a loop.
			dropped = append(dropped, r.ID)
			continue
		case rewrite:
			planned[r.SourcePath] = r.ID
		}
		list = append(list, r.Redirect)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM redirects WHERE id = ANY($1)`, dropped); err != nil {
		return false, err
	}
	// As in RecordTermMoveTx, a row owned by anything else at the old address,
	// or a pattern matching it with no exact row there, stays in charge.
	if atFrom != nil {
		if atFrom.termID != nil && *atFrom.termID == termID {
			planned[from] = atFrom.ID
		}
	} else if _, _, shadowed := NewTable(list).Lookup(from); !shadowed {
		planned[from] = uuid.Nil
	}

	for {
		after := []Redirect{}
		for _, r := range list {
			if _, ok := planned[r.SourcePath]; ok {
				r.Target = to
				if r.SourcePath == from {
					r.Status = 301
				}
			}
			after = append(after, r)
		}
		if _, ok := planned[from]; ok && atFrom == nil {
			after = append(after, Redirect{SourcePath: from, Target: to, Status: 301})
		}
		// Every new loop runs through `to`, the target of all planned redirects.
		hops, loop := NewTable(after).Follow(to)
		if !loop {
			break
		}
		skipped := false
		for _, hop := range hops {
			if _, ok := planned[hop.Rule.SourcePath]; ok && !hop.Slash {
				delete(planned, hop.Rule.SourcePath)
				skipped = true
			}
		}
		if !skipped {
			break
		}
	}

	var ids []uuid.UUID
	for _, id := range planned {
		if id != uuid.Nil {
			ids = append(ids, id)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, status = CASE WHEN source_path = $3 THEN 301 ELSE status END,
		updated_at = now() WHERE id = ANY($1)`, ids, to, from); err != nil {
		return false, err
	}
	id, recorded := planned[from]
	if recorded && id == uuid.Nil {
		newID, err := db.NewID()
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, term_id)
			VALUES ($1, $2, $3, 301, $4)`, newID, from, to, termID); err != nil {
			return false, err
		}
	}
	return recorded, nil
}

// redirectTermAddressTx points redirects aimed at from to `to` instead and
// records one from `from`, owned by termID.
func redirectTermAddressTx(ctx context.Context, tx pgx.Tx, patterns *Table, termID uuid.UUID, from, to string, manageRedirects bool) (bool, error) {
	if _, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, updated_at = now()
		WHERE target = $1 AND ($4 OR term_id = $3)`, from, to, termID, manageRedirects); err != nil {
		return false, err
	}
	// A row owned by anything else at the old address, or a pattern matching it
	// with no exact row there, shadowed the archive: the term never served that
	// address, so the rule stays in charge. A new exact row would override the pattern.
	_, _, shadowed := patterns.Lookup(from)
	id, err := db.NewID()
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, term_id)
		SELECT $2::uuid, $1, $3, 301, $4::uuid
		WHERE EXISTS (SELECT 1 FROM redirects WHERE source_path = $1) OR NOT $5::boolean
		ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
		WHERE redirects.term_id = EXCLUDED.term_id`,
		from, id, to, termID, shadowed)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// patternTableTx loads the pattern redirects into the table the front door
// matches requests with.
func patternTableTx(ctx context.Context, tx pgx.Tx) (*Table, error) {
	rows, err := tx.Query(ctx, `SELECT source_path, target, status FROM redirects WHERE match_kind = 'pattern'`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Redirect, error) {
		var r Redirect
		err := row.Scan(&r.SourcePath, &r.Target, &r.Status)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	return NewTable(list), nil
}
