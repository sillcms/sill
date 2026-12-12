package content

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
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
// skipped, and its error is returned after the rest are purged.
func (s *Store) PurgeTrash(ctx context.Context) error {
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
		_, err := s.write(ctx, id, nil, true, expired, false, func(tx pgx.Tx) (Entry, error) {
			return ScanEntry(tx.QueryRow(ctx, `DELETE FROM entries WHERE id = $1 RETURNING `+EntryCols, id))
		})
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
			continue
		}
		if ctx.Err() != nil {
			failed = append(failed, ctx.Err())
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

func TrashPurgePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return TrashPurgeArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
