package content

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

// OrphanedField is a key that stored entries hold a custom field value under
// and the content model no longer declares.
type OrphanedField struct {
	Type string
	Key  string
	// Entries counts an entry once, whether the key is in it, in its working
	// draft, in a release's copy of it or in several of them.
	Entries int
	// Values counts the values in the entry, in its working draft and in each
	// release separately.
	Values int
}

// OrphanedFields lists the undeclared keys by type and key. A key a field names
// in Was is declared: entries not saved since the rename still need it.
func (s *Store) OrphanedFields(ctx context.Context) ([]OrphanedField, error) {
	rows, err := s.pool.Query(ctx, `SELECT type, key, count(DISTINCT id)::int, count(*)::int FROM (
			SELECT e.id, e.type, k.key FROM entries e, jsonb_object_keys(e.fields) AS k(key)
			UNION ALL
			SELECT d.entry_id, d.type, k.key FROM entry_drafts d, jsonb_object_keys(d.fields) AS k(key)
			UNION ALL
			SELECT r.entry_id, r.type, k.key FROM release_entries r, jsonb_object_keys(r.fields) AS k(key)
		) stored GROUP BY type, key ORDER BY type, key`)
	if err != nil {
		return nil, err
	}
	stored, err := pgx.CollectRows(rows, pgx.RowToStructByPos[OrphanedField])
	if err != nil {
		return nil, err
	}
	var out []OrphanedField
	for _, o := range stored {
		if t, _ := s.model.Type(o.Type); !t.Declares(o.Key) && o.Key != focusKeywordKey {
			out = append(out, o)
		}
	}
	return out, nil
}

// PruneOrphanedFields removes the values OrphanedFields lists from entries,
// working drafts and releases, and returns what it removed, which is less when
// another prune got there first. Revisions keep theirs. It commits a batch of
// entries at a time, so with an error it still returns what is gone already, and
// running it again removes the rest.
func (s *Store) PruneOrphanedFields(ctx context.Context) ([]OrphanedField, error) {
	// Search text saved while a field was declared still holds its value.
	if err := s.RefreshSearchText(ctx); err != nil {
		return nil, err
	}
	orphans, err := s.OrphanedFields(ctx)
	if err != nil || len(orphans) == 0 {
		return nil, err
	}
	types, keys := make([]string, len(orphans)), make([]string, len(orphans))
	for i, o := range orphans {
		types[i], keys[i] = o.Type, o.Key
		orphans[i].Entries, orphans[i].Values = 0, 0
	}
	pruned := func() []OrphanedField {
		return slices.DeleteFunc(orphans, func(o OrphanedField) bool { return o.Values == 0 })
	}
	for after := uuid.Nil; ; {
		rows, err := s.pool.Query(ctx, `SELECT e.id FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id
			WHERE e.id > $1 AND EXISTS (SELECT 1 FROM unnest($2::text[], $3::text[]) AS o(type, key)
				WHERE o.type = e.type AND e.fields ? o.key OR o.type = d.type AND d.fields ? o.key
					OR EXISTS (SELECT 1 FROM release_entries r WHERE r.entry_id = e.id AND r.type = o.type AND r.fields ? o.key))
			ORDER BY e.id LIMIT 100`, after, types, keys)
		if err != nil {
			return pruned(), err
		}
		page, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return pruned(), err
		}
		if len(page) == 0 {
			return pruned(), nil
		}
		after = page[len(page)-1]
		removed, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]OrphanedField, error) { return s.pruneTx(ctx, tx, page, types, keys) })
		if err != nil {
			return pruned(), err
		}
		// No entry is in two batches, so the counts add up.
		for _, r := range removed {
			if i := slices.IndexFunc(orphans, func(o OrphanedField) bool { return o.Type == r.Type && o.Key == r.Key }); i >= 0 {
				orphans[i].Entries += r.Entries
				orphans[i].Values += r.Values
			}
		}
	}
}

// pruneTx removes keys[i] from the entries in ids of type types[i], from their
// working drafts and from releases, and counts what they held under any of
// keys. Versions stay, since no response shows these values.
func (s *Store) pruneTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, types, keys []string) ([]OrphanedField, error) {
	// A publish holds its release while it writes what it read from it, so this
	// waits for one that already read the values. It takes the release first too.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM releases WHERE status <> 'published' ORDER BY id FOR NO KEY UPDATE`); err != nil {
		return nil, err
	}
	if err := lockTranslationsTx(ctx, tx, ids...); err != nil {
		return nil, err
	}
	// Counted under the lock, so a value another prune removed is not counted.
	held, err := tx.Query(ctx, `SELECT type, key, count(DISTINCT id)::int, count(*)::int FROM (
			SELECT e.id, e.type, k.key FROM entries e, jsonb_object_keys(e.fields) AS k(key) WHERE e.id = ANY($1)
			UNION ALL
			SELECT d.entry_id, d.type, k.key FROM entry_drafts d, jsonb_object_keys(d.fields) AS k(key) WHERE d.entry_id = ANY($1)
			UNION ALL
			SELECT r.entry_id, r.type, k.key FROM release_entries r, jsonb_object_keys(r.fields) AS k(key) WHERE r.entry_id = ANY($1)
		) stored WHERE (type, key) IN (SELECT * FROM unnest($2::text[], $3::text[])) GROUP BY type, key`, ids, types, keys)
	if err != nil {
		return nil, err
	}
	removed, err := pgx.CollectRows(held, pgx.RowToStructByPos[OrphanedField])
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `UPDATE entries e SET fields = e.fields - o.keys
		FROM (SELECT type, array_agg(key) AS keys FROM unnest($2::text[], $3::text[]) AS u(type, key) GROUP BY type) o
		WHERE e.id = ANY($1) AND e.type = o.type AND e.fields ?| o.keys RETURNING e.id, e.status = 'published'`, ids, types, keys)
	if err != nil {
		return nil, err
	}
	var tags []string
	var id uuid.UUID
	var published bool
	if _, err := pgx.ForEachRow(rows, []any{&id, &published}, func() error {
		if published {
			tags = append(tags, "entry:"+id.String())
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE entry_drafts d SET fields = d.fields - o.keys
		FROM (SELECT type, array_agg(key) AS keys FROM unnest($2::text[], $3::text[]) AS u(type, key) GROUP BY type) o
		WHERE d.entry_id = ANY($1) AND d.type = o.type AND d.fields ?| o.keys`, ids, types, keys); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE release_entries r SET fields = r.fields - o.keys
		FROM (SELECT type, array_agg(key) AS keys FROM unnest($2::text[], $3::text[]) AS u(type, key) GROUP BY type) o
		WHERE r.entry_id = ANY($1) AND r.type = o.type AND r.fields ?| o.keys`, ids, types, keys); err != nil {
		return nil, err
	}
	if len(tags) == 0 {
		return removed, nil
	}
	// An API still running code that declares the fields shows their values.
	return removed, s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.Change{Kind: deploy.KindPublish, Summary: "Removed custom field values the content model no longer declares"})
}
