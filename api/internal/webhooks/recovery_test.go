package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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

func TestAnEntryEventWithoutAJobEnds(t *testing.T) {
	for _, tc := range []struct{ name, job, want string }{
		{"cut off in the last attempt", `state = 'discarded', attempt = 10, finalized_at = now()`, StatusFailed},
		{"running", `state = 'running', attempt = 10, attempted_at = now() - interval '3 days'`, StatusPending},
		{"waiting for a retry", `state = 'retryable', attempt = 9, scheduled_at = now() + interval '1 hour'`, StatusPending},
		{"not run for days", `created_at = now() - interval '3 days'`, StatusPending},
		{"scheduled", `state = 'scheduled', scheduled_at = now() + interval '1 hour'`, StatusPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			recv := newReceiver(t, http.StatusOK)
			createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
			if _, err := pool.Exec(t.Context(), `UPDATE river_job SET `+tc.job); err != nil {
				t.Fatal(err)
			}
			if err := cleanUp(t.Context(), pool, LogRetention, LogPerEndpoint); err != nil {
				t.Fatal(err)
			}
			got := logged(t, store, Filter{})[0]
			if got.Status != tc.want || (got.Error != "") != (tc.want == StatusFailed) {
				t.Fatalf("delivery = %s with error %q, want %s", got.Status, got.Error, tc.want)
			}
			if tc.want != StatusFailed {
				return
			}
			if _, err := store.Retry(t.Context(), got.ID); err != nil {
				t.Fatalf("sending it again = %v", err)
			}
			work(t, testWorker(t, pool, recv), takeJobs(t, pool))
			if got := logged(t, store, Filter{})[0]; got.Status != StatusDelivered || recv.hits.Load() != 1 {
				t.Errorf("delivery = %s after %d requests, want it delivered once", got.Status, recv.hits.Load())
			}
		})
	}
}

// waitForALock returns once another session waits for a lock, or an error when
// the call that should wait has returned or five seconds have passed.
func waitForALock(ctx context.Context, pool *pgxpool.Pool, returned chan error) error {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && len(returned) == 0; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil || waiting {
			return err
		}
	}
	return errors.New("the call did not wait for the lock")
}

// The delivery is dropped and sent again, here in one step, while the cleanup is
// about to end it.
func TestCleanUpLeavesADeliveryThatIsQueuedAgainMeanwhile(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	jobs := takeJobs(t, pool)
	cleaned := make(chan error, 1)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `UPDATE webhook_deliveries SET status = 'pending'`); err != nil {
			return err
		}
		if err := insertJobs(t.Context(), tx, insertOnlyClient(t, pool), []DeliverArgs{jobs[0].Args}); err != nil {
			return err
		}
		go func() { cleaned <- cleanUp(context.WithoutCancel(t.Context()), pool, LogRetention, LogPerEndpoint) }()
		return waitForALock(t.Context(), pool, cleaned)
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-cleaned; err != nil {
		t.Fatal(err)
	}
	if got := logged(t, store, Filter{})[0]; got.Status != StatusPending {
		t.Errorf("delivery = %s with error %q, want it still pending", got.Status, got.Error)
	}
}

func TestOnlyAnArrivedAttemptOverridesANewerJob(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  int
		dropped bool
		want    string
	}{
		{"failed", http.StatusInternalServerError, false, StatusPending},
		{"failed after a drop", http.StatusInternalServerError, true, StatusDropped},
		{"arrived", http.StatusOK, false, StatusDelivered},
		{"arrived after a drop", http.StatusOK, true, StatusDelivered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			var id uuid.UUID
			var jobs []*river.Job[DeliverArgs]
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					if err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
						return insertJobs(context.Background(), tx, insertOnlyClient(t, pool), []DeliverArgs{jobs[0].Args})
					}); err != nil {
						t.Error(err)
					}
					if tc.dropped {
						dropEvents(t, store, id)
					}
				}
				w.WriteHeader(tc.answer)
			}))
			t.Cleanup(srv.Close)
			id = createEndpoint(t, store, srv.URL, content.EventPublished).ID
			event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
			jobs = takeJobs(t, pool)
			jobs[0].Attempt = jobs[0].MaxAttempts
			w := &Worker{pool: pool, http: srv.Client(), secrets: testSecrets(t)}
			work(t, w, jobs)
			if got := logged(t, store, Filter{})[0]; got.Status != tc.want || got.Attempts != 1 {
				t.Errorf("delivery = %s after %d attempts, want it %s after 1", got.Status, got.Attempts, tc.want)
			}
			if tc.want != StatusDelivered {
				return
			}
			newer := takeJobs(t, pool)
			work(t, w, newer)
			if requests.Load() != 1 {
				t.Errorf("receiver got %d requests, want none from the newer job", requests.Load())
			}
			// The newer job may have been sending when the answer came.
			if err := w.record(t.Context(), newer[0].ID, newer[0].Args, outcome{at: time.Now(), sendErr: errors.New("webhook returned 500"), last: true}); err != nil {
				t.Fatal(err)
			}
			if got := logged(t, store, Filter{})[0]; got.Status != StatusDelivered {
				t.Errorf("delivery = %s after the newer job failed, want it still delivered", got.Status)
			}
		})
	}
}

func TestALateFailureAddsOnlyAnAttemptToADeliveredDelivery(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusAccepted, http.StatusInternalServerError)
	createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	w := testWorker(t, pool, recv)
	jobs := takeJobs(t, pool)
	id := jobs[0].Args.DeliveryID
	work(t, w, jobs)
	want, err := store.Delivery(t.Context(), id)
	if err != nil || want.Status != StatusDelivered || want.StatusCode == nil || *want.StatusCode != http.StatusAccepted {
		t.Fatalf("delivery = %+v, %v; want it delivered with 202", want, err)
	}
	read := func() string {
		t.Helper()
		got, err := store.Delivery(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return asJSON(t, got)
	}
	refused := http.StatusBadGateway
	for _, late := range []outcome{
		{at: time.Now().Add(time.Second), duration: time.Second, status: &refused, body: "bad gateway", sendErr: errors.New("webhook returned 502")},
		{at: time.Now().Add(time.Second), duration: time.Second, sendErr: errors.New("webhook: timeout"), last: true},
	} {
		if err := w.record(t.Context(), jobs[0].ID, jobs[0].Args, late); err != nil {
			t.Fatal(err)
		}
		want.Attempts++
		if got := read(); got != asJSON(t, want) {
			t.Errorf("after %q the delivery is\n%s, want\n%s", late.sendErr, got, asJSON(t, want))
		}
	}

	// Sent again by a person, it is open and shows its last attempt.
	if _, err := store.Retry(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	again := takeJobs(t, pool)
	again[0].Attempt = again[0].MaxAttempts
	work(t, w, again)
	got, err := store.Delivery(t.Context(), id)
	if err != nil || got.Status != StatusFailed || got.Attempts != 4 || got.StatusCode == nil || *got.StatusCode != http.StatusInternalServerError || got.Error == "" {
		t.Errorf("sent again and refused, the delivery is %+v, %v; want it failed with 500 after 4 attempts", got, err)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestAnAttemptSeesAJobQueuedWhileItWaits(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	// A test event writes nothing to its endpoint, so only the delivery's row
	// is shared with whoever queues it.
	createEndpoint(t, store, newReceiver(t, http.StatusOK).srv.URL, content.EventPublished)
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	job := takeJobs(t, pool)[0]
	job.Args.Event = EventTest
	recorded := make(chan error, 1)
	w := &Worker{pool: pool}
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `UPDATE webhook_deliveries SET status = 'pending'`); err != nil {
			return err
		}
		if err := insertJobs(t.Context(), tx, insertOnlyClient(t, pool), []DeliverArgs{job.Args}); err != nil {
			return err
		}
		go func() {
			recorded <- w.record(context.WithoutCancel(t.Context()), job.ID, job.Args, outcome{at: time.Now(), sendErr: errors.New("webhook returned 500"), last: true})
		}()
		return waitForALock(t.Context(), pool, recorded)
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-recorded; err != nil {
		t.Fatal(err)
	}
	if got := logged(t, store, Filter{})[0]; got.Status != StatusPending {
		t.Errorf("delivery = %s, want it still pending", got.Status)
	}
}

func TestAResendHeldBackForDaysKeepsItsMark(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	ctx := t.Context()
	failed := failedDeliveries(t, pool, e.ID, 9001, 21)
	for _, id := range failed[:20] {
		if _, err := store.Retry(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	// Twice off and on: the mark outlasts more than one wait.
	for range 2 {
		if _, err := store.Disable(ctx, e.ID); err != nil {
			t.Fatal(err)
		}
		// River deletes finished jobs after a day.
		work(t, testWorker(t, pool, recv), takeJobs(t, pool))
		if _, err := store.Enable(ctx, e.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Retry(ctx, failed[20]); !errors.Is(err, db.ErrConflict) || !strings.Contains(err.Error(), "20 deliveries") {
		t.Errorf("one more resend = %v, want a conflict that names the limit", err)
	}
	var manual, all int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE queue = $1), count(*) FROM river_job`, ManualQueue).Scan(&manual, &all); err != nil {
		t.Fatal(err)
	}
	if manual != 20 || all != 20 {
		t.Errorf("%d of %d jobs are on the queue of resends, want 20 of 20", manual, all)
	}
}

func TestTheMigrationMarksResendsThatExist(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	ctx := t.Context()
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	queued := failedDeliveries(t, pool, e.ID, 9001, 2)
	for _, id := range queued {
		if _, err := store.Retry(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	// The second is held back, so its job is over.
	if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE args @> '{"delivery_id": 9002}'`); err != nil {
		t.Fatal(err)
	}
	// As the release before left the rows.
	if _, err := pool.Exec(ctx, `ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS resent`); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile("../db/migrations/00150_webhook_delivery_resent.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(file), "-- +goose Down")
	for range 2 {
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	var marked []int64
	if err := pool.QueryRow(ctx, `SELECT array_agg(id ORDER BY id) FROM webhook_deliveries WHERE resent`).Scan(&marked); err != nil {
		t.Fatal(err)
	}
	if len(marked) != 2 || marked[0] != 9001 || marked[1] != 9002 {
		t.Errorf("marked = %v, want %v", marked, queued)
	}
}

func TestTestsOfManySlowEndpointsDelayNeitherResendsNorTheCleanup(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	reached, release := make(chan struct{}, 100), make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached <- struct{}{}
		<-release
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	for range 4 {
		stuck := createEndpoint(t, store, slow.URL, content.EventDeleted)
		if _, err := store.Test(t.Context(), stuck.ID); err != nil {
			t.Fatal(err)
		}
	}
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	startJobs(t, pool, &Worker{pool: pool, http: slow.Client(), secrets: testSecrets(t)}, 2)
	for range 2 {
		select {
		case <-reached:
		case <-time.After(10 * time.Second):
			t.Fatal("the slow receiver got no test")
		}
	}
	failed := failedDeliveries(t, pool, e.ID, 9001, 1)
	// Both test servers use the certificate that slow.Client trusts.
	if _, err := store.Retry(t.Context(), failed[0]); err != nil {
		t.Fatal(err)
	}
	cleanup, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cleanup.Insert(t.Context(), CleanupArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	var resent, cleaned bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && (!resent || !cleaned); time.Sleep(20 * time.Millisecond) {
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE id = 9001 AND status = 'delivered'),
			EXISTS (SELECT 1 FROM river_job WHERE kind = 'cleanup_webhook_deliveries' AND state = 'completed')`).Scan(&resent, &cleaned); err != nil {
			t.Fatal(err)
		}
	}
	if !resent || !cleaned {
		t.Errorf("while tests wait on slow receivers: resend delivered %v, cleanup done %v; want both", resent, cleaned)
	}
}
