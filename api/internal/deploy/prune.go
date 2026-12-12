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

// PurgeGenerationsBatch is how many rows one prune statement deletes at most.
// Each batch commits on its own, so a large backlog is cleared in bounded
// steps and a run cut short by its timeout keeps the batches it finished.
const PurgeGenerationsBatch = 5000

// PrunePurgeGenerations keeps the newest keep rows in (generation, tag) order,
// deletes the rest batch rows at a time and returns how many it deleted. The
// tag breaks ties, since one write gives all its tags one generation.
func PrunePurgeGenerations(ctx context.Context, pool *pgxpool.Pool, keep, batch int) (int64, error) {
	if keep < 1 || batch < 1 {
		return 0, fmt.Errorf("prune purge generations: keep %d, batch %d, want at least 1", keep, batch)
	}
	var total int64
	for {
		n, err := prunePurgeGenerationsBatch(ctx, pool, keep, batch)
		total += n
		if err != nil || n < int64(batch) {
			return total, err
		}
	}
}

// prunePurgeGenerationsBatch deletes by ctid so the delete is a TID scan over
// the batch's own rows; matching on tag lets the planner scan the whole table
// for every batch. A row upserted after the select gets a new ctid and stays.
func prunePurgeGenerationsBatch(ctx context.Context, pool *pgxpool.Pool, keep, batch int) (int64, error) {
	tag, err := pool.Exec(ctx, `DELETE FROM purge_generations WHERE ctid = ANY(ARRAY(
		SELECT ctid FROM purge_generations ORDER BY generation DESC, tag DESC OFFSET $1 LIMIT $2))`, keep, batch)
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
	_, err := PrunePurgeGenerations(ctx, w.pool, PurgeGenerationsKept, PurgeGenerationsBatch)
	return err
}

func PrunePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return PruneArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
