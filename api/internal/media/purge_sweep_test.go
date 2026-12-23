package media

import (
	"context"
	"log/slog"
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
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 1}, "deploy": {MaxWorkers: 1}},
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
