package releases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// ReasonSchedulerCannotPublish is the failure reason of a scheduled run whose
// scheduling user was removed, was deactivated or may no longer publish an
// entry in the release.
const ReasonSchedulerCannotPublish = auth.ReasonSchedulerCannotPublish

const reasonEntriesBlocked = "some entries cannot be published"

// Skipped is one entry a publish with skip_failed left in the release.
type Skipped struct {
	EntryID uuid.UUID `json:"entry_id"`
	Title   string    `json:"title"`
	Reason  string    `json:"reason"`
}

// entryReason turns content's blocker reason, which follows the entry's
// title, into one that reads on its own.
func entryReason(reason string) string {
	for _, verb := range []string{"is ", "has ", "needs ", "changed ", "conflicts "} {
		if strings.HasPrefix(reason, verb) {
			return "entry " + reason
		}
	}
	return reason
}

// Schedule sets the time a release publishes. u needs permission to publish
// every entry in it, as Publish does, and the run publishes as u.
// Scheduling a scheduled release again moves its time; scheduling a failed
// one clears its failure. seen is the UpdatedAt u last read, when given: a
// release whose entries or versions changed since is refused.
func (s *Store) Schedule(ctx context.Context, id uuid.UUID, publishAt time.Time, seen *time.Time, u *auth.User) (Release, error) {
	if u == nil {
		return Release{}, content.ErrForbidden
	}
	if !publishAt.After(time.Now()) {
		return Release{}, ValidationError{Msg: "publish_at must be in the future", Field: "publish_at"}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := auth.LockSchedulingTx(ctx, tx, u); err != nil {
			return err
		}
		status, err := s.lockForPublisherTx(ctx, tx, id, u)
		if err != nil {
			return err
		}
		if status != "open" && status != "scheduled" && status != "failed" {
			return db.Conflict("only an open, scheduled or failed release can be scheduled")
		}
		tag, err := tx.Exec(ctx, `UPDATE releases SET status = 'scheduled', publish_at = $2, scheduled_by = $3,
			failure_reason = '', updated_at = now() WHERE id = $1 AND ($4::timestamptz IS NULL OR updated_at = $4)`, id, publishAt, u.ID, seen)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return db.Conflict("the release changed since you opened it; check its entries and schedule it again")
		}
		_, err = tx.Exec(ctx, `UPDATE release_entries SET release_status = 'scheduled', failure_reason = '' WHERE release_id = $1`, id)
		if db.IsUniqueViolation(err) {
			return db.Conflict("an entry in the release is already in another open or scheduled release")
		}
		if err != nil {
			return err
		}
		return reserveAddressesTx(ctx, tx, id)
	})
	if err != nil {
		return Release{}, err
	}
	return s.Get(ctx, id, u)
}

// reserveAddressesTx is content.ReserveAddressesTx for every entry of a
// scheduled release.
func reserveAddressesTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	authors, err := entryAuthors(ctx, tx, id)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(authors))
	for i, a := range authors {
		ids[i] = a.entryID
	}
	return content.ReserveAddressesTx(ctx, tx, ids...)
}

// Unschedule returns a scheduled release to open, under the same permission
// rule as Schedule.
func (s *Store) Unschedule(ctx context.Context, id uuid.UUID, u *auth.User) (Release, error) {
	if u == nil {
		return Release{}, content.ErrForbidden
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := s.lockForPublisherTx(ctx, tx, id, u)
		if err != nil {
			return err
		}
		if status != "scheduled" {
			return db.Conflict("only a scheduled release can be unscheduled")
		}
		if _, err := tx.Exec(ctx, `UPDATE releases SET status = 'open', publish_at = NULL, scheduled_by = NULL,
			updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE release_entries SET release_status = 'open' WHERE release_id = $1`, id)
		return err
	})
	if err != nil {
		return Release{}, err
	}
	return s.Get(ctx, id, u)
}

// lockForPublisherTx locks the release and its entries and returns its status
// once u may publish every one. An empty release cannot be scheduled.
func (s *Store) lockForPublisherTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, u *auth.User) (string, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM releases WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	// Holding the entries makes a save that is under way finish first, and a
	// later one see the release's new status.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM entries WHERE id IN (SELECT entry_id FROM release_entries WHERE release_id = $1)
		ORDER BY id FOR NO KEY UPDATE`, id); err != nil {
		return "", err
	}
	authors, err := entryAuthors(ctx, tx, id)
	if err != nil {
		return "", err
	}
	if len(authors) == 0 {
		return "", db.Conflict("the release has no entries")
	}
	if !mayPublishAll(u, authors) {
		return "", content.ErrForbidden
	}
	return status, nil
}

// mayPublishAll is the permission Schedule, Unschedule and Publish need: u
// may publish every entry in the release, including ones u cannot see.
func mayPublishAll(u *auth.User, authors []entryAuthor) bool {
	for _, a := range authors {
		if !auth.CanPublishEntry(u, a.authorID) {
			return false
		}
	}
	return true
}

type entryAuthor struct {
	entryID  uuid.UUID
	authorID *uuid.UUID
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func entryAuthors(ctx context.Context, q querier, releaseID uuid.UUID) ([]entryAuthor, error) {
	rows, err := q.Query(ctx, `SELECT e.id, e.author_id FROM release_entries re JOIN entries e ON e.id = re.entry_id
		WHERE re.release_id = $1 ORDER BY e.id`, releaseID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (entryAuthor, error) {
		var a entryAuthor
		err := row.Scan(&a.entryID, &a.authorID)
		return a, err
	})
}

// PublishDue runs every scheduled release whose time has come. Each runs in
// its own transaction, so one release's error does not hold back the others.
func (s *Store) PublishDue(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id FROM releases WHERE status = 'scheduled' AND publish_at <= now()
		ORDER BY publish_at, id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if err := s.publishScheduled(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("publish release %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// publishScheduled publishes one due release as the user who scheduled it, or
// marks it failed with the reasons and publishes nothing. The release row lock
// and the status check under it make a repeated run a no-op.
func (s *Store) publishScheduled(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var name string
		var scheduledBy *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT name, scheduled_by FROM releases
			WHERE id = $1 AND status = 'scheduled' AND publish_at <= now() FOR NO KEY UPDATE SKIP LOCKED`, id).Scan(&name, &scheduledBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		pins, err := pinnedEntriesTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(pins) == 0 {
			return markFailedTx(ctx, tx, id, "the release has no entries", nil)
		}
		u, err := auth.ActiveUserTx(ctx, tx, scheduledBy)
		if err != nil {
			return err
		}
		if u == nil {
			return s.failForPermissionTx(ctx, tx, id, nil)
		}
		attempt, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		err = s.content.PublishPinnedTx(ctx, attempt, pins, u, name)
		if err == nil {
			if err := attempt.Commit(ctx); err != nil {
				return err
			}
			return markPublishedTx(ctx, tx, id, nil)
		}
		if rbErr := attempt.Rollback(ctx); rbErr != nil {
			return errors.Join(err, rbErr)
		}
		if errors.Is(err, content.ErrForbidden) {
			return s.failForPermissionTx(ctx, tx, id, u)
		}
		var conflict content.PublishConflictError
		if !errors.As(err, &conflict) {
			return err
		}
		reasons := make(map[uuid.UUID]string, len(conflict.Blockers))
		for _, b := range conflict.Blockers {
			if reasons[b.EntryID] == "" {
				reasons[b.EntryID] = entryReason(b.Reason)
			}
		}
		return markFailedTx(ctx, tx, id, reasonEntriesBlocked, reasons)
	})
}

// failForPermissionTx fails the release, naming each entry u may not publish.
// A nil u is a scheduling user who is gone or deactivated and blocks every
// entry.
func (s *Store) failForPermissionTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, u *auth.User) error {
	authors, err := entryAuthors(ctx, tx, id)
	if err != nil {
		return err
	}
	reasons := make(map[uuid.UUID]string, len(authors))
	for _, a := range authors {
		if !auth.CanPublishEntry(u, a.authorID) {
			reasons[a.entryID] = ReasonSchedulerCannotPublish
		}
	}
	return markFailedTx(ctx, tx, id, ReasonSchedulerCannotPublish, reasons)
}

func markFailedTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, entryReasons map[uuid.UUID]string) error {
	// A publish attempt can refuse before it locked every entry, and writing a
	// release_entries row makes PostgreSQL check the entry it names.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM entries WHERE id IN (SELECT entry_id FROM release_entries WHERE release_id = $1)
		ORDER BY id FOR NO KEY UPDATE`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE releases SET status = 'failed', failure_reason = $2, updated_at = now() WHERE id = $1`, id, reason); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE release_entries SET release_status = 'failed', failure_reason = '' WHERE release_id = $1`, id); err != nil {
		return err
	}
	for entryID, entryReason := range entryReasons {
		if _, err := tx.Exec(ctx, `UPDATE release_entries SET failure_reason = $3 WHERE release_id = $1 AND entry_id = $2`,
			id, entryID, entryReason); err != nil {
			return err
		}
	}
	return nil
}
