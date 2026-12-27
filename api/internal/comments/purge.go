package comments

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

// Retention is how long spam and trash stay before the daily purge deletes
// them for good, counted from when they entered that state.
const Retention = 30 * 24 * time.Hour

type PurgeArgs struct{}

func (PurgeArgs) Kind() string { return "purge_comments" }

func (PurgeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// PurgeWorker deletes spam and trash older than Retention.
type PurgeWorker struct {
	river.WorkerDefaults[PurgeArgs]
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
}

func NewPurgeWorker(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *PurgeWorker {
	return &PurgeWorker{pool: pool, notify: deploy.RequireNotifier(notify)}
}

func (w *PurgeWorker) Work(ctx context.Context, _ *river.Job[PurgeArgs]) error {
	return PurgeExpired(ctx, w.pool, w.notify)
}

// PurgeExpired deletes spam and trash whose state is older than Retention.
// Replies of a deleted first comment become first comments; when that makes
// one visible, its entry's comments tag is queued in the same transaction.
func PurgeExpired(ctx context.Context, pool *pgxpool.Pool, notifier deploy.PublicChangeNotifier) error {
	_, err := db.InTx(ctx, pool, func(tx pgx.Tx) (struct{}, error) {
		var doomed []uuid.UUID
		rows, err := tx.Query(ctx, `SELECT id FROM comments
			WHERE state IN ('spam', 'trash') AND state_changed_at < now() - make_interval(secs => $1)
			ORDER BY id FOR UPDATE`, Retention.Seconds())
		if err != nil {
			return struct{}{}, err
		}
		doomed, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (uuid.UUID, error) {
			var id uuid.UUID
			return id, row.Scan(&id)
		})
		if err != nil {
			return struct{}{}, err
		}
		if len(doomed) == 0 {
			return struct{}{}, nil
		}
		entryRows, err := tx.Query(ctx, `SELECT DISTINCT entry_id FROM comments WHERE id = ANY($1)`, doomed)
		if err != nil {
			return struct{}{}, err
		}
		entries, err := pgx.CollectRows(entryRows, func(row pgx.CollectableRow) (uuid.UUID, error) {
			var id uuid.UUID
			return id, row.Scan(&id)
		})
		if err != nil {
			return struct{}{}, err
		}
		states, err := scanStateRows(tx.Query(ctx, `SELECT c.id, c.entry_id, c.parent_id, c.state, c.version, c.email FROM comments c
			WHERE c.entry_id = ANY($1) ORDER BY c.id FOR UPDATE`, entries))
		if err != nil {
			return struct{}{}, err
		}
		doomedSet := map[uuid.UUID]bool{}
		for _, id := range doomed {
			doomedSet[id] = true
		}
		before := copyRows(states)
		after := map[uuid.UUID]rowState{}
		for id, row := range states {
			if doomedSet[id] {
				continue
			}
			if row.parentID != nil && doomedSet[*row.parentID] {
				row.parentID = nil
			}
			after[id] = row
		}
		if _, err := tx.Exec(ctx, `UPDATE comments SET parent_id = NULL WHERE parent_id = ANY($1)`, doomed); err != nil {
			return struct{}{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM comments WHERE id = ANY($1)`, doomed); err != nil {
			return struct{}{}, err
		}
		summary := "Purged an old comment"
		if len(doomed) != 1 {
			summary = fmt.Sprintf("Purged %d old comments", len(doomed))
		}
		return struct{}{}, notifyVisibilityTx(ctx, tx, deploy.RequireNotifier(notifier), visibilityChanges(before, after), summary)
	})
	return err
}

func PurgePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return PurgeArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
