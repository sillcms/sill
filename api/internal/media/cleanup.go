package media

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
)

type CleanupPendingArgs struct{}

func (CleanupPendingArgs) Kind() string { return "cleanup_pending_media" }

func (CleanupPendingArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupPendingArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
	store  *Store
}

func NewCleanupWorker(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier) *CleanupWorker {
	return &CleanupWorker{pool: pool, driver: driver, store: NewStore(pool, driver, notify, nil)}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupPendingArgs]) error {
	var deleteErrs []error
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, storage_key FROM media WHERE status='pending' AND created_at < now() - interval '24 hours' ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type pendingObject struct {
			id  uuid.UUID
			key string
		}
		var pending []pendingObject
		for rows.Next() {
			var row pendingObject
			if err := rows.Scan(&row.id, &row.key); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, row := range pending {
			if err := w.driver.Delete(ctx, row.key); err != nil && !errors.Is(err, storage.ErrNotFound) {
				deleteErrs = append(deleteErrs, err)
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM media WHERE id=$1 AND status='pending'`, row.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return errors.Join(append(deleteErrs, w.settleReplaces(ctx), w.sweepPendingObjects(ctx))...)
}

// settleReplaces finishes the replaces that could not do it themselves. One that
// still runs holds its row, so settling waits for it and then finds it in step.
func (w *CleanupWorker) settleReplaces(ctx context.Context) error {
	lister, ok := w.driver.(storage.Lister)
	if !ok {
		return nil
	}
	objects, err := lister.List(ctx, replaceKeyPrefix, "", sweepPageSize)
	if err != nil {
		return err
	}
	var errs []error
	for _, object := range objects {
		id, ok := keptFor(object.Key)
		if !ok {
			continue
		}
		settleCtx, cancel := context.WithTimeout(ctx, storageCleanupLimit)
		if _, err := w.store.settleReplace(settleCtx, id, object.Key, nil, true); err != nil {
			errs = append(errs, fmt.Errorf("settle the media replace that kept %s: %w", object.Key, err))
		}
		cancel()
	}
	return errors.Join(errs...)
}

// sweepPendingObjects removes pending/ objects that no pending row owns. A signed
// URL stays writable until it expires, so a completed upload's pending key can
// be written again after completion deleted it. The files that settleReplaces
// works from stay.
func (w *CleanupWorker) sweepPendingObjects(ctx context.Context) error {
	lister, ok := w.driver.(storage.Lister)
	if !ok {
		return nil
	}
	cutoff := time.Now().Add(-signedUploadTTL)
	after := ""
	for {
		objects, err := lister.List(ctx, pendingKeyPrefix, after, sweepPageSize)
		if err != nil {
			return err
		}
		if err := w.sweepPage(ctx, objects, cutoff); err != nil {
			return err
		}
		if len(objects) < sweepPageSize {
			return nil
		}
		after = objects[len(objects)-1].Key
	}
}

const sweepPageSize = 1000

func (w *CleanupWorker) sweepPage(ctx context.Context, objects []storage.ObjectInfo, cutoff time.Time) error {
	var keys []string
	for _, object := range objects {
		if _, kept := keptFor(object.Key); !kept && object.LastModified.Before(cutoff) {
			keys = append(keys, object.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	rows, err := w.pool.Query(ctx, `SELECT storage_key FROM media WHERE status='pending' AND storage_key = ANY($1)`, keys)
	if err != nil {
		return err
	}
	owned, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, key := range keys {
		if slices.Contains(owned, key) {
			continue
		}
		if err := w.driver.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	return nil
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupPendingArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
