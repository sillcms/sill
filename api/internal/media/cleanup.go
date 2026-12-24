package media

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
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
		Queue: PurgeQueue, MaxAttempts: 5,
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
	// tried is the last file that settleReplaces gave its full time. The job is
	// unique, so only one run at a time uses it.
	tried string
}

func NewCleanupWorker(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier, jobs JobInserter) *CleanupWorker {
	return &CleanupWorker{pool: pool, driver: driver, store: NewStore(pool, driver, notify, jobs)}
}

// Timeout is what settleReplaces can use and time for the sweep. It is shorter
// than the 5 minutes a restore waits for running jobs.
func (w *CleanupWorker) Timeout(*river.Job[CleanupPendingArgs]) time.Duration {
	return storageWorkLimit + storageCleanupLimit
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupPendingArgs]) error {
	settleErr := w.settleReplaces(ctx)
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
		return errors.Join(settleErr, err)
	}
	return errors.Join(append(deleteErrs, settleErr, w.sweepPendingObjects(ctx))...)
}

// settleReplaces finishes the replaces that could not do it themselves. It leaves
// out a file kept by one that can still run: a broken database session ends the
// row's lock but not the write to the storage. A later run settles that one.
//
// A file whose storage does not answer can use up the time of a run. Each run
// therefore starts after the last file that had its full time, and the first run
// of a server at a random one, so every file gets its turn.
func (w *CleanupWorker) settleReplaces(ctx context.Context) error {
	lister, ok := w.driver.(storage.Lister)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, storageWorkLimit)
	defer cancel()
	keys, listErr := listKept(ctx, lister, time.Now().Add(-replaceLimit()))
	if len(keys) == 0 {
		return listErr
	}
	start := rand.IntN(len(keys))
	if w.tried != "" {
		start = max(0, slices.IndexFunc(keys, func(key string) bool { return key > w.tried }))
	}
	errs := []error{listErr}
	for i, key := range slices.Concat(keys[start:], keys[:start]) {
		if ctx.Err() != nil {
			return errors.Join(append(errs, fmt.Errorf("%d more kept files wait for the next run: %w", len(keys)-i, ctx.Err()))...)
		}
		old, _ := keptFor(key)
		if _, err := w.store.settleReplace(ctx, old, key, nil); err != nil {
			errs = append(errs, fmt.Errorf("settle the media replace that kept %s: %w", key, err))
		}
		if i == 0 || ctx.Err() == nil {
			w.tried = key
		}
	}
	return errors.Join(errs...)
}

// listKept returns the files that replaces kept before cutoff. With an error come
// the files of the pages before it. It takes at most half the time of
// settleReplaces, which leaves the rest to settle them when the storage stops
// answering.
func listKept(ctx context.Context, lister storage.Lister, cutoff time.Time) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, storageWorkLimit/2)
	defer cancel()
	var keys []string
	for after := ""; ; {
		objects, err := lister.List(ctx, replaceKeyPrefix, after, sweepPageSize)
		if err != nil {
			return keys, fmt.Errorf("list the files that media replaces kept: %w", err)
		}
		for _, object := range objects {
			if _, ok := keptFor(object.Key); ok && object.LastModified.Before(cutoff) {
				keys = append(keys, object.Key)
			}
		}
		if len(objects) < sweepPageSize {
			return keys, nil
		}
		after = objects[len(objects)-1].Key
	}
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
