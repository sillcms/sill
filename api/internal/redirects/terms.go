package redirects

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TermRef is the part of a term that determines its archive URL.
type TermRef struct {
	Taxonomy string
	Slug     string
	Lang     string
}

// TermPath is the Go equivalent of web/src/lib/paths.ts termPath.
func TermPath(t TermRef, langs []Language) string {
	prefix := ""
	for _, lang := range langs {
		if lang.Code == t.Lang {
			if !lang.IsDefault && lang.URLPrefix != "" {
				prefix = lang.URLPrefix + "/"
			}
			break
		}
	}
	return "/" + prefix + t.Taxonomy + "/" + t.Slug + "/"
}

// RecordTermMoveTx records a permanent redirect from one term archive address
// to another, owned by termID. It follows RecordEntryMoveTx: without
// manageRedirects it changes only redirects termID owns, and a redirect anyone
// else owns at the new address fails with a ValidationError. It reports whether
// a redirect from the old address now points at the new one.
func RecordTermMoveTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, from, to string, manageRedirects bool) (bool, error) {
	if from == to {
		return false, nil
	}
	var owner *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT term_id FROM redirects WHERE source_path = $1 FOR UPDATE`, to).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return false, err
	case !manageRedirects && (owner == nil || *owner != termID):
		return false, ValidationError{Msg: "a managed redirect uses this address; ask an editor to remove it first", Field: "slug"}
	default:
		// The archive now lives at `to`: a redirect away from it would loop.
		if _, err := tx.Exec(ctx, `DELETE FROM redirects WHERE source_path = $1`, to); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, updated_at = now()
		WHERE target = $1 AND ($4 OR term_id = $3)`, from, to, termID, manageRedirects); err != nil {
		return false, err
	}
	// A row owned by anything else at the old address shadowed the archive, so
	// the term never served that address and the row is left alone.
	tag, err := tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, term_id)
		VALUES ($1, $2, $3, 301, $4)
		ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
		WHERE redirects.term_id = EXCLUDED.term_id`,
		uuid.New(), from, to, termID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
