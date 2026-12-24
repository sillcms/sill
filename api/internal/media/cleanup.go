package media

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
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
}

func NewCleanupWorker(pool *pgxpool.Pool, driver storage.Driver) *CleanupWorker {
	return &CleanupWorker{pool: pool, driver: driver}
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
	return errors.Join(append(deleteErrs, w.sweepPendingObjects(ctx))...)
}

// sweepPendingObjects removes pending/ objects that no pending row owns. A signed
// URL stays writable until it expires, so a completed upload's pending key can
// be written again after completion deleted it. The files of a replace are not
// uploads and stay (see replaceKeyPrefix).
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
		if object.LastModified.Before(cutoff) && !strings.HasPrefix(object.Key, replaceKeyPrefix) {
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
