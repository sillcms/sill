package media

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/testdb"
)

// outageDriver fails every object delete while the storage is down.
type outageDriver struct {
	memoryDriver
	mu   sync.Mutex
	down bool
}

func (d *outageDriver) Delete(ctx context.Context, key string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down {
		return errStorageDown
	}
	return d.memoryDriver.Delete(ctx, key)
}

func (d *outageDriver) stored(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.objects[key]
	return ok
}

func TestSweepDeletesTheObjectOfADiscardedDelete(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	const key = "2026/12/a.png"
	driver := &outageDriver{memoryDriver: memoryDriver{objects: map[string][]byte{key: {1}}}, down: true}
	workers := river.NewWorkers()
	river.AddWorker(workers, NewPurgeWorker(pool, driver, &testdb.Notifier{}))
	river.AddWorker(workers, NewDeletedSweepWorker(pool))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{PurgeQueue: {MaxWorkers: 1}, "deploy": {MaxWorkers: 1}},
		Workers: workers, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	if err := jobs.Start(ctx); err != nil {
		t.Fatalf("start river: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := jobs.Stop(stopCtx); err != nil {
			t.Errorf("stop river: %v", err)
		}
	})
	insert := func(args river.JobArgs, opts *river.InsertOpts) int64 {
		t.Helper()
		inserted, err := jobs.Insert(ctx, args, opts)
		if err != nil {
			t.Fatal(err)
		}
		return inserted.Job.ID
	}
	// waitFor returns once job id has made attempts attempts and is in state.
	waitFor := func(id int64, state string, attempts int) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			var gotState string
			var gotAttempts int
			if err := pool.QueryRow(ctx, `SELECT state, attempt FROM river_job WHERE id = $1`, id).Scan(&gotState, &gotAttempts); err != nil {
				t.Fatal(err)
			}
			if gotState == state && gotAttempts == attempts {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %d is %s after %d attempts, want %s after %d", id, gotState, gotAttempts, state, attempts)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	purge := insert(PurgeDeletedArgs{ID: uuid.New(), Key: key, Version: "0123abcd"}, &river.InsertOpts{MaxAttempts: 1})
	waitFor(purge, "discarded", 1)

	// The storage is still down: the job is tried and discarded again.
	insert(SweepDeletedArgs{}, nil)
	waitFor(purge, "discarded", 2)
	if !driver.stored(key) {
		t.Fatal("the object is gone while the storage is down")
	}

	driver.mu.Lock()
	driver.down = false
	driver.mu.Unlock()
	insert(SweepDeletedArgs{}, nil)
	waitFor(purge, "completed", 3)
	if driver.stored(key) {
		t.Fatal("the deleted file's object is still stored after the sweep")
	}
}

func TestSweepRevivesEveryDiscardedDeleteInOneRun(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	workers := river.NewWorkers()
	river.AddWorker(workers, NewDeletedSweepWorker(pool))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{SweepDeletedArgs{}.InsertOpts().Queue: {MaxWorkers: 1}},
		Workers: workers, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	// Nothing works this queue, so a revived job stays available.
	if _, err := pool.Exec(ctx, `INSERT INTO river_job (kind, args, queue, state, attempt, max_attempts, finalized_at)
		SELECT $1, '{}', 'unworked', 'discarded', 25, 25, now() - interval '1 hour' FROM generate_series(1, 2500)`,
		PurgeDeletedArgs{}.Kind()); err != nil {
		t.Fatal(err)
	}
	done, cancel := jobs.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer cancel()
	if err := jobs.Start(ctx); err != nil {
		t.Fatalf("start river: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := jobs.Stop(stopCtx); err != nil {
			t.Errorf("stop river: %v", err)
		}
	})
	if _, err := jobs.Insert(ctx, SweepDeletedArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-done:
		if event.Kind != river.EventKindJobCompleted {
			t.Fatalf("sweep failed: %v", event.Job.Errors)
		}
	case <-time.After(time.Minute):
		t.Fatal("the sweep did not finish")
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE state = 'discarded'`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("discarded deletes after one sweep = %d, want 0", left)
	}
}

func TestSweepKeepsOldDeletesAndRemovesOtherOldDiscardedJobs(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	workers := river.NewWorkers()
	river.AddWorker(workers, NewDeletedSweepWorker(pool))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{SweepDeletedArgs{}.InsertOpts().Queue: {MaxWorkers: 1}},
		Workers: workers, Logger: slog.New(slog.DiscardHandler),
		DiscardedJobRetentionPeriod: DiscardedJobRetention,
	})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO river_job (kind, args, queue, state, attempt, max_attempts, finalized_at) VALUES
		($1, '{}', 'unworked', 'discarded', 25, 25, now() - interval '30 days'),
		('other_recent', '{}', 'unworked', 'discarded', 25, 25, now() - interval '6 days')`,
		PurgeDeletedArgs{}.Kind()); err != nil {
		t.Fatal(err)
	}
	// More than one batch.
	if _, err := pool.Exec(ctx, `INSERT INTO river_job (kind, args, queue, state, attempt, max_attempts, finalized_at)
		SELECT 'other_old', '{}', 'unworked', 'discarded', 25, 25, now() - interval '8 days' FROM generate_series(1, 2500)`); err != nil {
		t.Fatal(err)
	}
	done, cancel := jobs.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer cancel()
	if err := jobs.Start(ctx); err != nil {
		t.Fatalf("start river: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := jobs.Stop(stopCtx); err != nil {
			t.Errorf("stop river: %v", err)
		}
	})
	if _, err := jobs.Insert(ctx, SweepDeletedArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-done:
		if event.Kind != river.EventKindJobCompleted {
			t.Fatalf("sweep failed: %v", event.Job.Errors)
		}
	case <-time.After(time.Minute):
		t.Fatal("the sweep did not finish")
	}
	rows, err := pool.Query(ctx, `SELECT kind || ' ' || state FROM river_job WHERE queue = 'unworked' ORDER BY kind`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"other_recent discarded", PurgeDeletedArgs{}.Kind() + " available"}
	if !slices.Equal(got, want) {
		t.Fatalf("jobs after the sweep = %q, want %q", got, want)
	}
}

func TestPurgeKeepsTheFileOfARestoredItem(t *testing.T) {
	pool := testdb.Open(t)
	const key = "2026/12/restored.png"
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, uploaded_by)
		VALUES ($1, $2, 'restored.png', 'image/png', 1, 'abc', $3)`, id, key, testdb.User(t, pool, "editor")); err != nil {
		t.Fatal(err)
	}
	driver := &outageDriver{memoryDriver: memoryDriver{objects: map[string][]byte{key: {1}}}}
	worker := NewPurgeWorker(pool, driver, &testdb.Notifier{})
	job := &river.Job[PurgeDeletedArgs]{Args: PurgeDeletedArgs{ID: id, Key: key, Version: "0123abcd"}}
	if err := worker.Work(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if !driver.stored(key) {
		t.Fatal("the delete removed the file of an item a restore brought back")
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM media WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := worker.Work(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if driver.stored(key) {
		t.Fatal("the file of a deleted item is still stored")
	}
}
