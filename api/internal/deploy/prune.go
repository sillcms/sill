package deploy

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// PurgeGenerationsKept is how many of the newest purge generation rows a prune
// leaves. Pruning older rows cannot make a cached page fresh again: an instance
// reads the table only when it reconciles (at startup, after a LISTEN reconnect
// or a Redis failure), and reconciling opens its purge gate at the newest
// generation, so every page rendered before that counts as purged anyway. The
// newest rows stay so that generation, and the shared store's, does not move
// back. Running instances get each purge from its notification, not the table.
const PurgeGenerationsKept = 1000

// PrunePurgeGenerations deletes every purge generation row older than the
// newest keep rows and returns how many it deleted. Rows that share the
// boundary generation all stay, since one write gives its tags one generation.
func PrunePurgeGenerations(ctx context.Context, pool *pgxpool.Pool, keep int) (int64, error) {
	if keep < 1 {
		return 0, fmt.Errorf("prune purge generations: keep %d, want at least 1", keep)
	}
	tag, err := pool.Exec(ctx, `DELETE FROM purge_generations WHERE generation < (
		SELECT generation FROM purge_generations ORDER BY generation DESC OFFSET $1 - 1 LIMIT 1)`, keep)
	if err != nil {
		return 0, fmt.Errorf("prune purge generations: %w", err)
	}
	return tag.RowsAffected(), nil
}

type PruneArgs struct{}

func (PruneArgs) Kind() string { return "prune_purge_generations" }

func (PruneArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// PruneWorker keeps purge_generations bounded; without it every purged tag,
// including those of deleted entries and media, stays forever.
type PruneWorker struct {
	river.WorkerDefaults[PruneArgs]
	pool *pgxpool.Pool
}

func NewPruneWorker(pool *pgxpool.Pool) *PruneWorker {
	return &PruneWorker{pool: pool}
}

func (w *PruneWorker) Work(ctx context.Context, _ *river.Job[PruneArgs]) error {
	_, err := PrunePurgeGenerations(ctx, w.pool, PurgeGenerationsKept)
	return err
}

func PrunePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return PruneArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
