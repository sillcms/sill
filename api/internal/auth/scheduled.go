package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ActiveUserTx loads the user a schedule runs as, with the rights they have
// now, or nil when id is nil or the user is gone or deactivated. It takes no
// lock: the caller holds the scheduled entry or release, which a change that
// takes rights away locks before the user (scheduledWork).
func ActiveUserTx(ctx context.Context, tx pgx.Tx, id *uuid.UUID) (*User, error) {
	if id == nil {
		return nil, nil
	}
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1 AND deactivated_at IS NULL`, *id))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// UnscheduleEntriesTx puts scheduled entries back to draft, for a schedule
// whose user may no longer publish them. The caller holds the entries locked.
func UnscheduleEntriesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE entries SET status = 'draft', version = version + 1, updated_at = now()
		WHERE id = ANY($1) AND status = 'scheduled'`, ids)
	return err
}

// ReasonSchedulerCannotPublish says why a schedule stopped whose user is gone,
// was deactivated or may no longer publish what it holds.
const ReasonSchedulerCannotPublish = "the user who scheduled it can no longer publish"

const reasonAuthorCannotPublish = "the author can no longer publish"

// scheduledWork holds the scheduled releases, and the entries scheduled
// themselves or by their working draft, that a user wrote or scheduled.
type scheduledWork struct {
	userID            uuid.UUID
	releases, entries []uuid.UUID
}

// lockScheduledWorkTx locks what may have to stop when the user loses rights.
// Call it before locking any user, in the order db.InTx gives.
func lockScheduledWorkTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (scheduledWork, error) {
	w := scheduledWork{userID: userID}
	lock := func(sql string) ([]uuid.UUID, error) {
		rows, err := tx.Query(ctx, sql, userID)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}
	var err error
	if w.releases, err = lock(`SELECT id FROM releases WHERE status = 'scheduled' AND (scheduled_by = $1 OR id IN (
			SELECT m.release_id FROM release_entries m JOIN entries e ON e.id = m.entry_id WHERE e.author_id = $1))
		ORDER BY id FOR UPDATE`); err != nil {
		return w, err
	}
	w.entries, err = lock(`SELECT id FROM entries WHERE id IN (
			SELECT id FROM entries WHERE status = 'scheduled' AND (author_id = $1 OR scheduled_by = $1)
			UNION SELECT d.entry_id FROM entry_drafts d JOIN entries e ON e.id = d.entry_id
				WHERE d.publish_at IS NOT NULL AND (e.author_id = $1 OR d.scheduled_by = $1))
		ORDER BY id FOR UPDATE`)
	return w, err
}

// stopTx stops what u, the user as they are now or nil once they are gone, may
// no longer publish: work they wrote, whoever scheduled it, and work they
// scheduled for others. Each kind stops where its scheduled run would leave it:
// entries go back to draft, drafts need a review and releases fail.
func (w scheduledWork) stopTx(ctx context.Context, tx pgx.Tx, u *User) error {
	if u.Has(CapEntriesPublishAny) {
		return nil
	}
	own := u.Has(CapEntriesPublishOwn)
	const stops = `(e.author_id = $2 AND NOT $3 OR s.scheduled_by = $2 AND NOT ($3 AND e.author_id IS NOT DISTINCT FROM $2))`

	rows, err := tx.Query(ctx, `SELECT e.id FROM entries e JOIN entries s ON s.id = e.id
		WHERE e.id = ANY($1) AND e.status = 'scheduled' AND `+stops, w.entries, w.userID, own)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	if err := UnscheduleEntriesTx(ctx, tx, ids); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE entry_drafts s SET needs_review = true,
			needs_review_reason = CASE WHEN s.scheduled_by = $2 THEN $4 ELSE $5 END
		FROM entries e WHERE e.id = s.entry_id AND e.id = ANY($1) AND s.publish_at IS NOT NULL AND NOT s.needs_review AND `+stops,
		w.entries, w.userID, own, ReasonSchedulerCannotPublish, reasonAuthorCannotPublish); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH blocked AS (
			SELECT s.id, m.entry_id, CASE WHEN s.scheduled_by = $2 THEN $4 ELSE $5 END AS reason
			FROM releases s JOIN release_entries m ON m.release_id = s.id JOIN entries e ON e.id = m.entry_id
			WHERE s.id = ANY($1) AND s.status = 'scheduled' AND `+stops+`
		), failed AS (
			UPDATE releases r SET status = 'failed', failure_reason = b.reason, updated_at = now()
			FROM (SELECT DISTINCT id, reason FROM blocked) b WHERE r.id = b.id
		)
		UPDATE release_entries m SET release_status = 'failed',
			failure_reason = coalesce((SELECT b.reason FROM blocked b WHERE b.id = m.release_id AND b.entry_id = m.entry_id), '')
		WHERE m.release_id IN (SELECT id FROM blocked)`,
		w.releases, w.userID, own, ReasonSchedulerCannotPublish, reasonAuthorCannotPublish)
	return err
}
