package content

import (
	"context"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// OrphanedField is a key that stored entries hold a custom field value under
// and the content model no longer declares.
type OrphanedField struct {
	Type string
	Key  string
	// Entries counts an entry once, whether the key is in it, in its working
	// draft, in a release's copy of it or in several of them.
	Entries int
}

// OrphanedFields lists the undeclared keys by type and key. A key a field names
// in Was is declared: entries not saved since the rename still need it.
func (s *Store) OrphanedFields(ctx context.Context) ([]OrphanedField, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]OrphanedField, error) { return s.orphanedFieldsTx(ctx, tx) })
}

func (s *Store) orphanedFieldsTx(ctx context.Context, tx pgx.Tx) ([]OrphanedField, error) {
	rows, err := tx.Query(ctx, `SELECT type, key, count(DISTINCT id)::int FROM (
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
		if t, _ := s.model.Type(o.Type); !t.Declares(o.Key) {
			out = append(out, o)
		}
	}
	return out, nil
}

// PruneOrphanedFields removes the values OrphanedFields lists from entries,
// working drafts and releases, and returns what it removed. Revisions keep theirs. No
// response shows these values, so nothing public changes and the entries'
// versions stay.
func (s *Store) PruneOrphanedFields(ctx context.Context) ([]OrphanedField, error) {
	// Search text saved while a field was declared still holds its value.
	if err := s.RefreshSearchText(ctx); err != nil {
		return nil, err
	}
	var orphans []OrphanedField
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A publish holds its release while it writes what it read from it, so this
		// waits for one that already read the values.
		_, err := tx.Exec(ctx, `SELECT 1 FROM releases WHERE status <> 'published' ORDER BY id FOR NO KEY UPDATE`)
		if err != nil {
			return err
		}
		if orphans, err = s.orphanedFieldsTx(ctx, tx); err != nil {
			return err
		}
		for _, o := range orphans {
			if _, err := tx.Exec(ctx, `UPDATE entries SET fields = fields - $2::text WHERE type = $1 AND fields ? $2`, o.Type, o.Key); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE entry_drafts SET fields = fields - $2::text WHERE type = $1 AND fields ? $2`, o.Type, o.Key); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE release_entries SET fields = fields - $2::text WHERE type = $1 AND fields ? $2`, o.Type, o.Key); err != nil {
				return err
			}
		}
		return nil
	})
	return orphans, err
}
