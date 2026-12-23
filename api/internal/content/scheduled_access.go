package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
)

// goesLiveLaterSQL reports whether the entries row aliased e goes live later
// without another decision: the entry is scheduled, its working draft is, or a
// scheduled release holds it.
const goesLiveLaterSQL = `(e.status = 'scheduled'
	OR EXISTS (SELECT 1 FROM entry_drafts sd WHERE sd.entry_id = e.id AND sd.publish_at IS NOT NULL)
	OR EXISTS (SELECT 1 FROM release_entries sr WHERE sr.entry_id = e.id AND sr.release_status = 'scheduled'))`

// CheckSaveTx is ErrForbidden unless u may change what the entry publishes, by
// auth.CanSaveEntry. A nil u is an internal caller. Callers hold the entry row
// locked, so a schedule made meanwhile is either seen here or waits.
func CheckSaveTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User) error {
	if u == nil {
		return nil
	}
	var authorID *uuid.UUID
	var status string
	var scheduled bool
	if err := tx.QueryRow(ctx, `SELECT e.author_id, e.status, `+goesLiveLaterSQL+` FROM entries e WHERE e.id = $1`, entryID).
		Scan(&authorID, &status, &scheduled); err != nil {
		return err
	}
	if !auth.CanSaveEntry(u, authorID, status, scheduled) {
		return ErrForbidden
	}
	return nil
}
