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
// else owns at the new address fails with a ValidationError. A pattern matching
// the new address fails it even with manageRedirects, because removing the
// pattern would change every other address it covers. It reports whether a
// redirect from the old address now points at the new one.
func RecordTermMoveTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, from, to string, manageRedirects bool) (bool, error) {
	if from == to {
		return false, nil
	}
	// The front door serves a matching pattern before the archive, so the move
	// would leave the archive unreachable.
	var shadowed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM redirects WHERE `+patternMatchesPath+`)`, to).Scan(&shadowed); err != nil {
		return false, err
	}
	if shadowed {
		return false, ValidationError{Msg: "a redirect pattern covers this address; change the pattern first", Field: "slug"}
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
	// A row owned by anything else at the old address, or a pattern matching it
	// with no exact row there, shadowed the archive: the term never served that
	// address, so the rule stays in charge. A new exact row would override the pattern.
	tag, err := tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, term_id)
		SELECT $2::uuid, $1, $3, 301, $4::uuid
		WHERE EXISTS (SELECT 1 FROM redirects WHERE source_path = $1)
			OR NOT EXISTS (SELECT 1 FROM redirects WHERE `+patternMatchesPath+`)
		ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
		WHERE redirects.term_id = EXCLUDED.term_id`,
		from, uuid.New(), to, termID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
