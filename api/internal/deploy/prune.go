package deploy

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// PurgeGenerationsKept is how many of the newest purge generation rows a prune
// leaves. Pruning older rows cannot make a cached page fresh again: an instance
// reads the table only when it reconciles (at startup, after a LISTEN reconnect
// or a Redis failure), and reconciling opens its purge gate at the newest
// generation, so every page rendered before that counts as purged anyway. For
// public API responses the gate opens at the newest row of a content tag or,
// when none is left in a table of at least this many rows, at the oldest row
// kept, which no pruned row is newer than. The newest rows stay so that generation, and the shared store's, does not move
// back. Running instances get each purge from its notification, not the table.
const PurgeGenerationsKept = 1000

// PurgeGenerationsBatch is how many rows one prune statement deletes at most.
// Each batch commits on its own, so a large backlog is cleared in bounded
// steps and a run cut short by its timeout keeps the batches it finished.
const PurgeGenerationsBatch = 5000

// PurgeGenerationsMaxBatches caps the batches in one run, so a site that writes
// new tags as fast as a run deletes old ones cannot keep a run going forever.
// The cap clears 2,500,000 rows; the next hourly run takes the rest.
const PurgeGenerationsMaxBatches = 500

// PrunePurgeGenerations keeps the newest keep rows in (generation, tag) order,
// deletes the rest batch rows at a time and returns how many it deleted. The
// tag breaks ties, since one write gives all its tags one generation.
//
// A run stops when a batch finds no row past the newest keep, not when a batch
// deletes fewer than batch rows: a row upserted while its batch deletes moves
// to a new ctid and stays, so a short batch does not mean the table is at its
// bound.
func PrunePurgeGenerations(ctx context.Context, pool *pgxpool.Pool, keep, batch int) (int64, error) {
	if keep < 1 || batch < 1 {
		return 0, fmt.Errorf("prune purge generations: keep %d, batch %d, want at least 1", keep, batch)
	}
	var total int64
	for range PurgeGenerationsMaxBatches {
		selected, deleted, err := prunePurgeGenerationsBatch(ctx, pool, keep, batch)
		total += deleted
		if err != nil || selected == 0 {
			return total, err
		}
	}
	return total, nil
}

// prunePurgeGenerationsBatch selects up to batch rows past the newest keep,
// deletes them and returns how many it selected and how many it deleted. It
// deletes by ctid so the delete is a TID scan over the batch's own rows;
// matching on tag lets the planner scan the whole table for every batch. A row
// upserted after the select gets a new ctid and stays, so deleted can be less
// than selected.
func prunePurgeGenerationsBatch(ctx context.Context, pool *pgxpool.Pool, keep, batch int) (selected, deleted int64, err error) {
	type batchResult struct {
		selected int64
		deleted  int64
	}
	result, err := db.InTx(ctx, pool, func(tx pgx.Tx) (batchResult, error) {
		rows, err := tx.Query(ctx, `SELECT ctid::text FROM purge_generations
			ORDER BY generation DESC, tag DESC OFFSET $1 LIMIT $2`, keep, batch)
		if err != nil {
			return batchResult{}, err
		}
		ctids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return batchResult{}, err
		}
		if len(ctids) == 0 {
			return batchResult{}, nil
		}

		// Lock candidates in tag order before deleting: RecordTagsTx upserts
		// tags in that order, so writers cannot wait on each other in opposite
		// orders. https://github.com/sillcms/sill/issues/399
		rows, err = tx.Query(ctx, `SELECT ctid::text FROM purge_generations
			WHERE ctid = ANY($1::tid[]) ORDER BY tag FOR UPDATE`, ctids)
		if err != nil {
			return batchResult{}, err
		}
		locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return batchResult{}, err
		}
		if len(locked) == 0 {
			return batchResult{selected: int64(len(ctids))}, nil
		}
		tag, err := tx.Exec(ctx, `DELETE FROM purge_generations WHERE ctid = ANY($1::tid[])`, locked)
		if err != nil {
			return batchResult{}, err
		}
		return batchResult{selected: int64(len(ctids)), deleted: tag.RowsAffected()}, nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("prune purge generations: %w", err)
	}
	return result.selected, result.deleted, nil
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
