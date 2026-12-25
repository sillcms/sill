package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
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

// lockUserTx locks the user row and returns the user with the rights they have
// until the caller's change, or nil when they are gone or deactivated. The lock
// waits for a sign-in or a credential being issued, which take a share lock, but
// not for a row that only names the user, so their own saves cannot hold it up.
func lockUserTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*User, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, id); err != nil {
		return nil, err
	}
	return ActiveUserTx(ctx, tx, &id)
}

// UnscheduleEntriesTx puts scheduled entries back to draft, for a schedule whose
// user may no longer publish them or whose address the site has reserved. The
// caller holds the entries locked.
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
// themselves or by their working draft, that the users wrote or scheduled. For a
// delete it also holds the other releases and entries that name them.
type scheduledWork struct {
	users             []uuid.UUID
	releases, entries []uuid.UUID
}

// schedulingLockKey is the advisory lock between scheduling and taking rights
// away. It is taken before any row lock.
const schedulingLockKey = `hashtext('scheduling')`

// errRightsChanged refuses a schedule whose user lost a right to publish after
// the request loaded them.
var errRightsChanged = db.Conflict("what you may publish changed; reload the page and try again")

// LockSchedulingTx is the first statement of a transaction in which u schedules
// something. A change that takes rights away waits for it and then sees the
// schedule, or has committed and is seen here. A nil u is an internal caller.
func LockSchedulingTx(ctx context.Context, tx pgx.Tx, u *User) error {
	if u == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+schedulingLockKey+`)`); err != nil {
		return err
	}
	now, err := ActiveUserTx(ctx, tx, &u.ID)
	if err != nil {
		return err
	}
	if now == nil || losesPublishing(u, now) {
		return errRightsChanged
	}
	return nil
}

// lockScheduledWorkTx locks what may have to stop when the users lose rights.
// Call it before locking any user, in the order db.InTx gives. deleting also
// locks every other release and entry that names a user, since the delete
// clears them.
func lockScheduledWorkTx(ctx context.Context, tx pgx.Tx, users []uuid.UUID, deleting bool) (scheduledWork, error) {
	w := scheduledWork{users: users}
	// A statement of its own, so that the ones below see what it waited for.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+schedulingLockKey+`)`); err != nil {
		return w, err
	}
	lock := func(sql string, args ...any) ([]uuid.UUID, error) {
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}
	var err error
	// FOR UPDATE would also hold back a save of an entry this waits for: updating
	// its own pin twice makes the foreign key check read the release.
	if w.releases, err = lock(`SELECT id FROM releases WHERE status = 'scheduled' AND (scheduled_by = ANY($1) OR id IN (
			SELECT m.release_id FROM release_entries m JOIN entries e ON e.id = m.entry_id WHERE e.author_id = ANY($1)))
			OR $2 AND ARRAY[owner_id, scheduled_by] && $1
		ORDER BY id FOR NO KEY UPDATE`, users, deleting); err != nil {
		return w, err
	}
	w.entries, err = lock(`SELECT id FROM entries WHERE id IN (
			SELECT id FROM entries WHERE status = 'scheduled' AND (author_id = ANY($1) OR scheduled_by = ANY($1))
			UNION SELECT d.entry_id FROM entry_drafts d JOIN entries e ON e.id = d.entry_id
				WHERE d.publish_at IS NOT NULL AND (e.author_id = ANY($1) OR d.scheduled_by = ANY($1))
			UNION SELECT id FROM entries WHERE $2 AND ARRAY[author_id, created_by, updated_by, updated_by_impersonator,
				published_by, scheduled_by, source_changed_by] && $1
			UNION SELECT entry_id FROM entry_drafts WHERE $2 AND ARRAY[updated_by, scheduled_by] && $1)
		ORDER BY id FOR NO KEY UPDATE`, users, deleting)
	return w, err
}

// losesPublishing reports whether a right to publish that was has is missing in now.
func losesPublishing(was, now *User) bool {
	return was.Has(CapEntriesPublishOwn) && !now.Has(CapEntriesPublishOwn) ||
		was.Has(CapEntriesPublishAny) && !now.Has(CapEntriesPublishAny)
}

// stopTx stops what each of the users loses the right to publish when they
// change from was to now: work they wrote, whoever scheduled it, and work they
// scheduled for others. For one user, was is what lockUserTx returned; now is nil
// once they are gone, which stops everything they scheduled. A right they never had stops nothing, so an
// editor's schedule of a contributor's entry stands. Each kind stops where its
// scheduled run would leave it: entries go back to draft, drafts need a review
// and releases fail.
func (w scheduledWork) stopTx(ctx context.Context, tx pgx.Tx, was, now *User) error {
	gone := now == nil
	lostOwn := was.Has(CapEntriesPublishOwn) && !now.Has(CapEntriesPublishOwn)
	lostAny := was.Has(CapEntriesPublishAny) && !now.Has(CapEntriesPublishAny)
	if !gone && !losesPublishing(was, now) {
		return nil
	}
	const stops = `(e.author_id = ANY($2) AND $3 OR s.scheduled_by = ANY($2) AND ($4 OR $5 AND e.author_id IS DISTINCT FROM s.scheduled_by))`

	rows, err := tx.Query(ctx, `SELECT e.id FROM entries e JOIN entries s ON s.id = e.id
		WHERE e.id = ANY($1) AND e.status = 'scheduled' AND `+stops, w.entries, w.users, lostOwn, gone, lostAny)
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
			needs_review_reason = CASE WHEN s.scheduled_by = ANY($2) THEN $6 ELSE $7 END
		FROM entries e WHERE e.id = s.entry_id AND e.id = ANY($1) AND s.publish_at IS NOT NULL AND NOT s.needs_review AND `+stops,
		w.entries, w.users, lostOwn, gone, lostAny, ReasonSchedulerCannotPublish, reasonAuthorCannotPublish); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH blocked AS (
			SELECT s.id, m.entry_id, CASE WHEN s.scheduled_by = ANY($2) THEN $6 ELSE $7 END AS reason
			FROM releases s JOIN release_entries m ON m.release_id = s.id JOIN entries e ON e.id = m.entry_id
			WHERE s.id = ANY($1) AND s.status = 'scheduled' AND `+stops+`
		), failed AS (
			UPDATE releases r SET status = 'failed', failure_reason = b.reason, updated_at = now()
			FROM (SELECT DISTINCT id, reason FROM blocked) b WHERE r.id = b.id
		)
		UPDATE release_entries m SET release_status = 'failed',
			failure_reason = coalesce((SELECT b.reason FROM blocked b WHERE b.id = m.release_id AND b.entry_id = m.entry_id), '')
		WHERE m.release_id IN (SELECT id FROM blocked)`,
		w.releases, w.users, lostOwn, gone, lostAny, ReasonSchedulerCannotPublish, reasonAuthorCannotPublish)
	return err
}
