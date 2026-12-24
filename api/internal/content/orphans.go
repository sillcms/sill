package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/deploy"
)

// OrphanedField is a key that stored entries hold a custom field value under
// and the content model no longer declares.
type OrphanedField struct {
	Type string
	Key  string
	// Entries counts an entry once, whether the key is in it, in its working
	// draft or in both.
	Entries int
	// Values counts the entry's value and its working draft's separately.
	Values int
}

// OrphanedFields lists the undeclared keys by type and key. A key a field names
// in Was is declared: entries not saved since the rename still need it.
func (s *Store) OrphanedFields(ctx context.Context) ([]OrphanedField, error) {
	rows, err := s.pool.Query(ctx, `SELECT type, key, count(DISTINCT id)::int, count(*)::int FROM (
			SELECT e.id, e.type, k.key FROM entries e, jsonb_object_keys(e.fields) AS k(key)
			UNION ALL
			SELECT d.entry_id, d.type, k.key FROM entry_drafts d, jsonb_object_keys(d.fields) AS k(key)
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
		if t, _ := s.model.Type(o.Type); !t.Declares(o.Key) {
			out = append(out, o)
		}
	}
	return out, nil
}

// PruneOrphanedFields removes the values OrphanedFields lists from entries and
// working drafts, and returns that list. Revisions and release pins keep
// theirs. It commits a batch of entries at a time, so after an error some
// values are gone and running it again removes the rest.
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
	}
	for after := uuid.Nil; ; {
		rows, err := s.pool.Query(ctx, `SELECT e.id FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id
			WHERE e.id > $1 AND EXISTS (SELECT 1 FROM unnest($2::text[], $3::text[]) AS o(type, key)
				WHERE o.type = e.type AND e.fields ? o.key OR o.type = d.type AND d.fields ? o.key)
			ORDER BY e.id LIMIT 100`, after, types, keys)
		if err != nil {
			return nil, err
		}
		page, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return orphans, nil
		}
		after = page[len(page)-1]
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return s.pruneTx(ctx, tx, page, types, keys) }); err != nil {
			return nil, err
		}
	}
}

// pruneTx removes keys[i] from the entries in ids of type types[i] and from
// their working drafts. Versions stay, since no response shows these values.
func (s *Store) pruneTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, types, keys []string) error {
	if err := lockTranslationsTx(ctx, tx, ids...); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE entries e SET fields = e.fields - o.keys
		FROM (SELECT type, array_agg(key) AS keys FROM unnest($2::text[], $3::text[]) AS u(type, key) GROUP BY type) o
		WHERE e.id = ANY($1) AND e.type = o.type AND e.fields ?| o.keys RETURNING e.id, e.status = 'published'`, ids, types, keys)
	if err != nil {
		return err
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
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE entry_drafts d SET fields = d.fields - o.keys
		FROM (SELECT type, array_agg(key) AS keys FROM unnest($2::text[], $3::text[]) AS u(type, key) GROUP BY type) o
		WHERE d.entry_id = ANY($1) AND d.type = o.type AND d.fields ?| o.keys`, ids, types, keys); err != nil {
		return err
	}
	if len(tags) == 0 {
		return nil
	}
	// An API still running code that declares the fields shows their values.
	return s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.Change{Kind: deploy.KindPublish, Summary: "Removed custom field values the content model no longer declares"})
}
