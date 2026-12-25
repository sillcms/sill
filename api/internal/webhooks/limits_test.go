package webhooks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// failedDeliveries adds n finished deliveries of entry events, with IDs from
// first on.
func failedDeliveries(t *testing.T, pool *pgxpool.Pool, endpoint uuid.UUID, first, n int64) []int64 {
	t.Helper()
	rows, err := pool.Query(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status, attempts)
		SELECT id, $1, 'entry.published', '{"slug":"hello"}', 'failed', 10 FROM generate_series($2::bigint, $2 + $3 - 1) AS id RETURNING id`, endpoint, first, n)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// allAtOnce runs every call at the same time and counts those that worked. The
// others have to end in a conflict.
func allAtOnce(t *testing.T, calls int, call func(i int) error) int {
	t.Helper()
	results := make(chan error, calls)
	var start sync.WaitGroup
	start.Add(1)
	for i := range calls {
		go func() {
			start.Wait()
			results <- call(i)
		}()
	}
	start.Done()
	worked := 0
	for range calls {
		if err := <-results; err == nil {
			worked++
		} else if !errors.Is(err, db.ErrConflict) {
			t.Errorf("call = %v, want a conflict", err)
		}
	}
	return worked
}

func TestAtMostFiveTestsWaitForAnEndpoint(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	ctx := t.Context()
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	failedDeliveries(t, pool, e.ID, 9001, 1)
	if _, err := store.Retry(ctx, 9001); err != nil {
		t.Fatal(err)
	}
	if n := allAtOnce(t, 12, func(int) error { _, err := store.Test(ctx, e.ID); return err }); n != 5 {
		t.Fatalf("%d of 12 tests were queued at once, want 5", n)
	}
	dropEvents(t, store, e.ID)
	if _, err := store.Test(ctx, e.ID); !errors.Is(err, db.ErrConflict) || !strings.Contains(err.Error(), "5 test events") {
		t.Errorf("a sixth test after dropping what waits = %v, want a conflict that names the limit", err)
	}
	other := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	if _, err := store.Test(ctx, other.ID); err != nil {
		t.Errorf("a test for another endpoint = %v", err)
	}
	finished := takeJobs(t, pool)
	work(t, testWorker(t, pool, recv), finished)
	for range 4 {
		if _, err := store.Test(ctx, e.ID); err != nil {
			t.Fatalf("a test after the others have a result = %v", err)
		}
	}
	tests := logged(t, store, Filter{EndpointID: e.ID, Status: StatusDelivered})
	if n := allAtOnce(t, 2, func(i int) error { _, err := store.Retry(ctx, tests[i].ID); return err }); n != 1 {
		t.Errorf("%d finished tests were sent again next to 4 waiting ones, want 1", n)
	}
}

func TestAtMostTwentyResendsWaitForAnEndpoint(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	ctx := t.Context()
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	if _, err := store.Test(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	failed := failedDeliveries(t, pool, e.ID, 9001, 30)
	if n := allAtOnce(t, len(failed), func(i int) error { _, err := store.Retry(ctx, failed[i]); return err }); n != 20 {
		t.Fatalf("%d of 30 deliveries were queued again at once, want 20", n)
	}
	left := logged(t, store, Filter{Status: StatusFailed})
	if len(left) != 10 {
		t.Errorf("%d deliveries are still failed, want the 10 that were refused", len(left))
	}
	full := func(when string) {
		t.Helper()
		if _, err := store.Retry(ctx, left[0].ID); !errors.Is(err, db.ErrConflict) || !strings.Contains(err.Error(), "20 deliveries") {
			t.Errorf("one more %s = %v, want a conflict that names the limit", when, err)
		}
	}
	full("while they are queued")

	// Turning the endpoint off and on moves none of them to the queue of the
	// other endpoints' events.
	if _, err := store.Disable(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	w := testWorker(t, pool, recv)
	work(t, w, queuedJobs(t, pool))
	if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now()`); err != nil {
		t.Fatal(err)
	}
	if on, err := store.Enable(ctx, e.ID, true); err != nil || on.Waiting != 0 {
		t.Fatalf("Enable = %+v, %v", on, err)
	}
	full("after the endpoint was off and on")
	queues := map[string]int{}
	rows, err := pool.Query(ctx, `SELECT queue FROM river_job WHERE finalized_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		queues[name]++
	}
	if queues["webhooks"] != 1 || queues["webhooks_manual"] != 20 {
		t.Errorf("jobs per queue = %v, want the event in webhooks and the 20 resends in webhooks_manual", queues)
	}
	work(t, w, takeJobs(t, pool))
	if _, err := store.Retry(ctx, left[0].ID); err != nil {
		t.Errorf("one more after the others are delivered = %v", err)
	}
}

// startJobs runs the delivery queues with a server's number of workers.
func startJobs(t *testing.T, pool *pgxpool.Pool, w *Worker, manualWorkers int) {
	t.Helper()
	workers := river.NewWorkers()
	river.AddWorker(workers, w)
	jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:            map[string]river.QueueConfig{"webhooks": {MaxWorkers: 4}, "webhooks_manual": {MaxWorkers: manualWorkers}},
		Workers:           workers,
		FetchPollInterval: 100 * time.Millisecond,
		TestOnly:          true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = jobs.StopAndCancel(ctx)
	})
}

func TestSlowTestsAndResendsDoNotDelayAnotherEndpoint(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	reached, release := make(chan struct{}, 100), make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached <- struct{}{}
		<-release
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	stuck := createEndpoint(t, store, slow.URL, content.EventDeleted)
	for range 4 {
		if _, err := store.Test(t.Context(), stuck.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range failedDeliveries(t, pool, stuck.ID, 9001, 8) {
		if _, err := store.Retry(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	recv := newReceiver(t, http.StatusOK)
	other := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	startJobs(t, pool, testWorker(t, pool, recv), 2)
	for range 2 {
		select {
		case <-reached:
		case <-time.After(10 * time.Second):
			t.Fatal("the slow receiver got no request")
		}
	}
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(logged(t, store, Filter{EndpointID: other.ID, Status: StatusDelivered})) == 1 {
			return
		}
	}
	t.Error("the other endpoint's event was not delivered while the slow receiver held its tests and resends")
}

func TestATestGoesBeforeWhatIsSentAgain(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	events := make(chan string, 10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { events <- r.Header.Get("X-CMS-Event") }))
	t.Cleanup(srv.Close)
	e := createEndpoint(t, store, srv.URL, content.EventPublished)
	for _, id := range failedDeliveries(t, pool, e.ID, 9001, 3) {
		if _, err := store.Retry(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Test(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	startJobs(t, pool, &Worker{pool: pool, http: srv.Client(), secrets: testSecrets(t)}, 1)
	select {
	case first := <-events:
		if first != EventTest {
			t.Errorf("first request = %s, want the test", first)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no request")
	}
}

// openJobs lists the jobs of a delivery that River has not finished.
func openJobs(t *testing.T, pool *pgxpool.Pool, delivery int64) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT state || ' in ' || queue || ' after ' || attempt FROM river_job
		WHERE kind = 'webhook_delivery' AND finalized_at IS NULL AND args @> jsonb_build_object('delivery_id', $1::bigint) ORDER BY id`, delivery)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// plannedRetry queues an event, lets its first attempt fail, and leaves the job
// as River does between two attempts.
func plannedRetry(t *testing.T, pool *pgxpool.Pool, w *Worker, endpoint uuid.UUID, beforeLog bool) int64 {
	t.Helper()
	if beforeLog {
		if _, err := insertOnlyClient(t, pool).Insert(t.Context(), testJob(0, endpoint).Args, nil); err != nil {
			t.Fatal(err)
		}
	} else {
		event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	}
	job := queuedJobs(t, pool)[0]
	work(t, w, []*river.Job[DeliverArgs]{job})
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'retryable', attempt = 9, scheduled_at = now() + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if beforeLog {
		return job.ID
	}
	return job.Args.DeliveryID
}

func TestAResendReplacesThePlannedRetry(t *testing.T) {
	for _, beforeLog := range []bool{false, true} {
		t.Run(fmt.Sprintf("job from before the log %v", beforeLog), func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			recv := newReceiver(t, http.StatusInternalServerError, http.StatusOK)
			e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			w := testWorker(t, pool, recv)
			id := plannedRetry(t, pool, w, e.ID, beforeLog)
			dropEvents(t, store, e.ID)
			if _, err := store.Retry(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			if jobs := openJobs(t, pool, id); !slices.Equal(jobs, []string{"available in webhooks_manual after 0"}) {
				t.Fatalf("jobs of the delivery = %q, want only the new one", jobs)
			}
			work(t, w, takeJobs(t, pool))
			if got, err := store.Delivery(t.Context(), id); err != nil || got.Status != StatusDelivered || recv.hits.Load() != 2 {
				t.Errorf("delivery = %+v, %v after %d requests, want it delivered by the second", got.Delivery, err, recv.hits.Load())
			}
		})
	}
}

func TestAResendWaitsForThePlannedRetryRiverIsStarting(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusInternalServerError)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	id := plannedRetry(t, pool, testWorker(t, pool, recv), e.ID, false)
	dropEvents(t, store, e.ID)
	resent := make(chan error, 1)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `UPDATE river_job SET state = 'running', attempted_at = now()`); err != nil {
			return err
		}
		go func() {
			_, err := store.Retry(context.WithoutCancel(t.Context()), id)
			resent <- err
		}()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var waiting bool
			if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil || waiting {
				return err
			}
			if len(resent) > 0 {
				break
			}
		}
		return errors.New("the resend did not wait for the job")
	}); err != nil {
		t.Error(err)
	}
	if err := <-resent; !errors.Is(err, db.ErrConflict) || !strings.Contains(err.Error(), "being sent") {
		t.Errorf("Retry while the attempt starts = %v, want a conflict", err)
	}
	if jobs := openJobs(t, pool, id); !slices.Equal(jobs, []string{"running in webhooks after 9"}) {
		t.Errorf("jobs of the delivery = %q, want only the one that runs", jobs)
	}
	if got, err := store.Delivery(t.Context(), id); err != nil || got.Status != StatusDropped {
		t.Errorf("delivery = %+v, %v; want it dropped as before", got.Delivery, err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'retryable'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Retry(t.Context(), id); err != nil {
		t.Errorf("Retry after the attempt = %v", err)
	}
}

func TestOnlyTheNewestJobSendsADelivery(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusInternalServerError, http.StatusInternalServerError, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	w := testWorker(t, pool, recv)
	id := plannedRetry(t, pool, w, e.ID, false)
	planned := queuedJobs(t, pool)[0]
	// A server of the release before this one adds a job and leaves the other.
	if _, err := insertOnlyClient(t, pool).Insert(t.Context(), planned.Args, nil); err != nil {
		t.Fatal(err)
	}
	planned.Attempt = planned.MaxAttempts
	work(t, w, []*river.Job[DeliverArgs]{planned})
	if got, err := store.Delivery(t.Context(), id); err != nil || got.Status != StatusPending || recv.hits.Load() != 1 {
		t.Errorf("after the older job's last attempt = %+v, %v with %d requests, want the delivery left to the newer one", got.Delivery, err, recv.hits.Load())
	}
	newest := queuedJobs(t, pool)[1]
	work(t, w, []*river.Job[DeliverArgs]{newest, newest})
	if got, err := store.Delivery(t.Context(), id); err != nil || got.Status != StatusDelivered || recv.hits.Load() != 3 {
		t.Errorf("after the newer job = %+v, %v with %d requests, want it delivered by the third", got.Delivery, err, recv.hits.Load())
	}
}

func TestATestWithoutAResultEnds(t *testing.T) {
	const old = `created_at = now() - interval '4 minutes'`
	for _, tc := range []struct{ name, job, want string }{
		{"queued just now", `attempt = 0`, StatusPending},
		{"cut off during the attempt", `state = 'running', attempt = 1, attempted_at = now(), ` + old, StatusFailed},
		{"never run", old, StatusFailed},
		{"result not saved", `state = 'discarded', attempt = 1, finalized_at = now()`, StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			recv := newReceiver(t, http.StatusOK)
			e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			// Someone sends a test of last week again, so only its job is new.
			first, err := store.Test(t.Context(), e.ID)
			if err != nil {
				t.Fatal(err)
			}
			w := testWorker(t, pool, recv)
			work(t, w, takeJobs(t, pool))
			if _, err := pool.Exec(t.Context(), `UPDATE webhook_deliveries SET created_at = now() - interval '7 days'`); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Retry(t.Context(), first.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `UPDATE river_job SET `+tc.job); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload) VALUES (9001, $1, 'entry.published', '{}')`, e.ID); err != nil {
				t.Fatal(err)
			}
			if err := cleanUp(t.Context(), pool, LogRetention, LogPerEndpoint); err != nil {
				t.Fatal(err)
			}
			got, err := store.Delivery(t.Context(), first.ID)
			if err != nil || got.Status != tc.want || (got.Error != "") != (tc.want == StatusFailed) {
				t.Errorf("test = %+v, %v; want %s", got.Delivery, err, tc.want)
			}
			if entry, err := store.Delivery(t.Context(), 9001); err != nil || entry.Status != StatusPending {
				t.Errorf("entry event = %+v, %v; want it still pending", entry.Delivery, err)
			}
			work(t, w, queuedJobs(t, pool))
			if sent := recv.hits.Load() == 2; sent != (tc.want == StatusPending) {
				t.Errorf("the job sent the test %v after it was %s", sent, tc.want)
			}
		})
	}
}

func TestAQueuedTestHoldsNoAddress(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, false)
	e := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	if _, err := store.Test(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := store.Update(t.Context(), e.ID, Changes{URL: "https://b.example.test/hook", Events: Events}, false)
	if err != nil || moved.URL != "https://b.example.test/hook" {
		t.Fatalf("Update with a test queued = %+v, %v; want the new address", moved, err)
	}
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	if _, err := store.Update(t.Context(), e.ID, Changes{URL: "https://c.example.test/hook", Events: Events}, false); !errors.Is(err, ErrAddressHeld) {
		t.Errorf("Update with an entry event queued too = %v, want ErrAddressHeld", err)
	}
}
