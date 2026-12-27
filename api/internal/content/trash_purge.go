package content

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/comments"
	"gocms/api/internal/db"
)

// TrashRetention is how long an entry stays in the trash before the trash
// purge deletes it for good.
const TrashRetention = 30 * 24 * time.Hour

func purgeAt(trashedAt *time.Time) *time.Time {
	if trashedAt == nil {
		return nil
	}
	t := trashedAt.Add(TrashRetention)
	return &t
}

type TrashPurgeArgs struct{}

func (TrashPurgeArgs) Kind() string { return "purge_trashed_entries" }

func (TrashPurgeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// TrashPurgeWorker deletes entries that have been in the trash longer than
// TrashRetention.
type TrashPurgeWorker struct {
	river.WorkerDefaults[TrashPurgeArgs]
	store *Store
}

func NewTrashPurgeWorker(store *Store) *TrashPurgeWorker {
	return &TrashPurgeWorker{store: store}
}

func (w *TrashPurgeWorker) Work(ctx context.Context, _ *river.Job[TrashPurgeArgs]) error {
	return w.store.PurgeTrash(ctx)
}

// PurgeTrash deletes every entry trashed more than TrashRetention ago, each
// through the same path as Delete so its revisions, terms and drafts go with
// it. The age is checked again on the locked row, so an entry restored after
// the candidates were read is kept. An entry whose delete fails is logged and
// skipped, and its error is returned after the rest are purged. A restore
// marker is handled first (see FinishRestore), and a marker written while the
// purge runs stops it.
func (s *Store) PurgeTrash(ctx context.Context) error {
	if _, err := FinishRestore(ctx, s.pool, false); err != nil {
		return fmt.Errorf("restart restored trash: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM entries
		WHERE trashed_at < now() - make_interval(secs => $1) ORDER BY trashed_at`, TrashRetention.Seconds())
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-TrashRetention)
	expired := func(before Entry) bool {
		return before.Status == "trash" && before.TrashedAt != nil && before.TrashedAt.Before(cutoff)
	}
	var purged []uuid.UUID
	var failed []error
	for _, id := range ids {
		_, err := s.writeAfter(ctx, id, nil, true, expired, false, func(tx pgx.Tx) error {
			return comments.LockModerationTx(ctx, tx)
		}, func(tx pgx.Tx) (Entry, error) {
			if err := checkNoRestoreTx(ctx, tx); err != nil {
				return Entry{}, err
			}
			return ScanEntry(tx.QueryRow(ctx, `DELETE FROM entries WHERE id = $1 RETURNING `+EntryCols, id))
		})
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
			continue
		}
		if ctx.Err() != nil {
			failed = append(failed, ctx.Err())
			break
		}
		if errors.Is(err, errRestoreStarted) {
			// The next run gives the restored trash fresh days first.
			failed = append(failed, err)
			break
		}
		if err != nil {
			// One entry that cannot be deleted must not hold back the rest,
			// which come after it because candidates go oldest first.
			slog.ErrorContext(ctx, "trashed entry not purged", "event", "content.trash_purge_failed", "entry_id", id, "err", err)
			failed = append(failed, fmt.Errorf("purge entry %s: %w", id, err))
			continue
		}
		purged = append(purged, id)
	}
	if len(purged) > 0 {
		slog.InfoContext(ctx, "trashed entries purged", "event", "content.trash_purged", "count", len(purged), "entry_ids", purged)
	}
	return errors.Join(failed...)
}

// RestoreMarkerTable holds one row while a restore may have left restored
// trash with the backup's trashed_at: pg_restore loads entries before it
// creates the trigger that sets it. Backups leave the table out, so a
// restore never drops or overwrites the row.
const RestoreMarkerTable = "trash_restore_marker"

var errRestoreStarted = errors.New("a restore started; trash purge stopped")

// MarkRestore writes the restore marker. A restore commits it before
// pg_restore starts, so until FinishRestore runs the purge deletes nothing
// whose trashed_at came from a backup.
func MarkRestore(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `INSERT INTO trash_restore_marker DEFAULT VALUES ON CONFLICT DO NOTHING`)
	return err
}

// restartRestoredTrashSQL gives every entry in the trash a fresh
// TrashRetention. A backup from before trashed_at existed has no column to
// reset. scripts/restore.sh runs the same statement.
const restartRestoredTrashSQL = `DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid = to_regclass('entries') AND attname = 'trashed_at' AND NOT attisdropped) THEN
		UPDATE entries SET trashed_at = now() WHERE status = 'trash';
	END IF;
END
$$`

// FinishRestore restarts the trash clock and deletes the restore marker in
// one transaction, and reports whether it reset anything. A restore calls it
// with always set once pg_restore succeeds; the purge calls it without, so
// it resets only while the marker is there, which covers a restore that
// crashed or failed after pg_restore and one run by scripts/restore.sh.
// Entries are updated before the marker is deleted, the order the purge's
// deletes take the same locks in.
func FinishRestore(ctx context.Context, pool *pgxpool.Pool, always bool) (bool, error) {
	return db.InTx(ctx, pool, func(tx pgx.Tx) (bool, error) {
		if !always {
			var marked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trash_restore_marker)`).Scan(&marked); err != nil || !marked {
				return false, err
			}
		}
		if _, err := tx.Exec(ctx, restartRestoredTrashSQL); err != nil {
			return false, err
		}
		_, err := tx.Exec(ctx, `DELETE FROM trash_restore_marker`)
		return err == nil, err
	})
}

// checkNoRestoreTx fails when the restore marker is there. The share lock
// makes a restore's MarkRestore wait for this delete to commit, so every
// delete either finishes before the restore starts or sees the marker.
func checkNoRestoreTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `LOCK TABLE trash_restore_marker IN SHARE MODE`); err != nil {
		return err
	}
	var marked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trash_restore_marker)`).Scan(&marked); err != nil {
		return err
	}
	if marked {
		return errRestoreStarted
	}
	return nil
}

func TrashPurgePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return TrashPurgeArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
