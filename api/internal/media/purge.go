package media

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
)

// JobInserter queues River jobs in the caller's transaction; *river.Client[pgx.Tx] is one.
type JobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// PurgeDeletedArgs is the cleanup a media delete leaves after its row is gone:
// the object to remove and the cached copies to drop once it is. The delete
// queues it in its own transaction, so the key and version outlive the request.
// A failed replace of the file queues it again (settleReplace).
type PurgeDeletedArgs struct {
	ID      uuid.UUID `json:"id"`
	Key     string    `json:"key"`
	Version string    `json:"version"`
}

func (PurgeDeletedArgs) Kind() string { return "purge_deleted_media" }

// PurgeQueue holds the object deletes, their sweep and the cleanup of pending
// files. It is separate from the default and deploy queues so that a storage outage
// never holds up email or a publish.
const PurgeQueue = "media_purge"

func (PurgeDeletedArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: PurgeQueue}
}

type PurgeWorker struct {
	river.WorkerDefaults[PurgeDeletedArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
	notify deploy.PublicChangeNotifier
}

func NewPurgeWorker(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier) *PurgeWorker {
	return &PurgeWorker{pool: pool, driver: driver, notify: deploy.RequireNotifier(notify)}
}

// Work deletes the object, then purges again. The delete's own purge commits
// while the object is still stored, so a request in between can cache a
// resized copy for a year; purging once the object is gone drops that copy. A
// failure at either step makes River run the job again, and a missing object
// counts as deleted, so a rerun after the object delete finishes the purge.
// The purge names no change of its own: a run that drains it with the delete
// does not count it, and a run that drains it alone is a cache_purge run,
// which history leaves out.
func (w *PurgeWorker) Work(ctx context.Context, job *river.Job[PurgeDeletedArgs]) error {
	a := job.Args
	// Every write stores under a fresh attempt key, even one that reuses the
	// deleted row's id (attemptKey), so only a restored backup brings the key
	// back. Its file is in use again and must stay. A bundle import stores
	// files under the keys it names, and refuses one that this job still has to
	// delete (ImportCandidatesTx) or is queued for meanwhile (ImportDeletes).
	var inUse bool
	if err := w.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM media WHERE storage_key = $1)`, a.Key).Scan(&inUse); err != nil {
		return fmt.Errorf("look up media key: %w", err)
	}
	if inUse {
		return nil
	}
	if err := w.driver.Delete(ctx, a.Key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		return w.notify.PublicContentChangedTx(ctx, tx, fileTags(a.ID, a.Key, a.Version),
			deploy.Change{Kind: deploy.KindRepurge})
	})
}
