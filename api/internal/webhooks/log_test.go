package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// event queues one event the way a content write does.
func event(t *testing.T, pool *pgxpool.Pool, name string, e content.Entry) {
	t.Helper()
	e.ID, e.Type = uuid.New(), "post"
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return NewNotifier(insertOnlyClient(t, pool), "https://site.example.test").EntryEventTx(t.Context(), tx, name, e)
	}); err != nil {
		t.Fatal(err)
	}
}

// queuedJobs reads the queued jobs oldest first, as River hands them to a worker
// for their next attempt.
func queuedJobs(t *testing.T, pool *pgxpool.Pool) []*river.Job[DeliverArgs] {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT id, args, max_attempts FROM river_job WHERE kind = 'webhook_delivery' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*river.Job[DeliverArgs], error) {
		job := &river.Job[DeliverArgs]{JobRow: &rivertype.JobRow{Attempt: 1}}
		var raw []byte
		if err := row.Scan(&job.ID, &raw, &job.MaxAttempts); err != nil {
			return nil, err
		}
		return job, json.Unmarshal(raw, &job.Args)
	})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func takeJobs(t *testing.T, pool *pgxpool.Pool) []*river.Job[DeliverArgs] {
	t.Helper()
	jobs := queuedJobs(t, pool)
	if _, err := pool.Exec(t.Context(), `DELETE FROM river_job WHERE kind = 'webhook_delivery'`); err != nil {
		t.Fatal(err)
	}
	return jobs
}

func testWorker(t *testing.T, pool *pgxpool.Pool, recv *receiver) *Worker {
	t.Helper()
	return &Worker{pool: pool, http: recv.srv.Client(), secrets: testSecrets(t)}
}

func work(t *testing.T, w *Worker, jobs []*river.Job[DeliverArgs]) {
	t.Helper()
	for _, job := range jobs {
		_ = w.Work(t.Context(), job) // A failed attempt is in the log.
	}
}

func logged(t *testing.T, store *Store, f Filter) []Delivery {
	t.Helper()
	list, err := store.Deliveries(t.Context(), f, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func endpoint(t *testing.T, store *Store) Endpoint {
	t.Helper()
	list, err := store.List(t.Context(), 0, 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v; want one endpoint", list, err)
	}
	return list[0]
}

func (r *receiver) lastRequest() (http.Header, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.header, string(r.body)
}

func TestUpdateReplacesTheSettingsAndChecksThem(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, false)
	e := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	in := Changes{Name: " Search index ", URL: "https://b.example.test/hook", Events: []string{content.EventDeleted}, Languages: []string{"en", "en"}}
	got, err := store.Update(t.Context(), e.ID, in, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Search index" || got.URL != in.URL || !slices.Equal(got.Events, in.Events) || !slices.Equal(got.Languages, []string{"en"}) {
		t.Errorf("Update = %+v", got)
	}
	for field, bad := range map[string]func(*Changes){
		"name":      func(c *Changes) { c.Name = strings.Repeat("é", 101) },
		"url":       func(c *Changes) { c.URL = "https://169.254.169.254/latest" },
		"events":    func(c *Changes) { c.Events = nil },
		"languages": func(c *Changes) { c.Languages = []string{"xx"} },
	} {
		change := in
		bad(&change)
		_, err := store.Update(t.Context(), e.ID, change, true)
		if verr, ok := errors.AsType[ValidationError](err); !ok || verr.Field != field {
			t.Errorf("Update with a bad %s = %v, want its ValidationError", field, err)
		}
	}
	for _, readsPayloads := range []bool{true, false} {
		if _, err := store.Update(t.Context(), uuid.New(), in, readsPayloads); !errors.Is(err, ErrNotFound) {
			t.Errorf("Update of no endpoint = %v, want ErrNotFound", err)
		}
	}
}

func TestANewAddressWaitsForAnEventBeingQueued(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, false)
	e := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	updated := make(chan error, 1)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if err := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test").
			EntryEventTx(t.Context(), tx, content.EventPublished, content.Entry{ID: uuid.New(), Type: "post", Slug: "hello", Lang: "en"}); err != nil {
			return err
		}
		go func() {
			_, err := store.Update(context.WithoutCancel(t.Context()), e.ID, Changes{URL: "https://b.example.test/hook", Events: Events}, false)
			updated <- err
		}()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var waiting bool
			if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil || waiting {
				return err
			}
			if len(updated) > 0 {
				break
			}
		}
		return errors.New("the change did not wait for the content write")
	}); err != nil {
		t.Error(err)
	}
	if err := <-updated; !errors.Is(err, ErrAddressHeld) {
		t.Errorf("Update = %v, want ErrAddressHeld", err)
	}
	if got := endpoint(t, store); got.URL != e.URL {
		t.Errorf("address = %s, want %s", got.URL, e.URL)
	}
}

func TestAnEndpointHearsOnlyAboutItsLanguages(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, false)
	every := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	english, err := store.Create(t.Context(), Input{Changes: Changes{URL: "https://b.example.test/hook", Events: []string{content.EventPublished}, Languages: []string{"en"}}})
	if err != nil {
		t.Fatal(err)
	}
	event(t, pool, content.EventPublished, content.Entry{Slug: "hallo", Lang: "de"})
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	if got := logged(t, store, Filter{EndpointID: every.ID}); len(got) != 2 {
		t.Errorf("endpoint without languages got %d events, want 2", len(got))
	}
	if got := logged(t, store, Filter{EndpointID: english.ID}); len(got) != 1 {
		t.Errorf("English endpoint got %d events, want 1", len(got))
	}
}

func TestSecretsAreSealedInTheDatabase(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	made, err := store.Create(t.Context(), Input{Changes: Changes{URL: recv.srv.URL, Events: Events}})
	if err != nil {
		t.Fatal(err)
	}
	if len(made.Secret) != 64 {
		t.Fatalf("made secret has %d characters, want 64", len(made.Secret))
	}
	given, err := store.Create(t.Context(), Input{Changes: Changes{URL: recv.srv.URL, Events: Events}, Secret: testSecret})
	if err != nil || given.Secret != "" {
		t.Errorf("create with a secret of the caller's = %q, %v; want no secret back", given.Secret, err)
	}
	var row string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(e::text, ' ') FROM webhook_endpoints e`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, made.Secret) || strings.Contains(row, testSecret) {
		t.Errorf("a secret is readable in the database: %s", row)
	}

	job := testJob(1, made.ID)
	if err := testWorker(t, pool, recv).Work(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	h, body := recv.lastRequest()
	if got, want := h.Get("X-CMS-Signature"), hmacHex(made.Secret, body); got != want {
		t.Errorf("signature = %q, want the made secret's %q", got, want)
	}

	// A sealed value copied to another endpoint does not open there.
	if _, err := pool.Exec(t.Context(), `UPDATE webhook_endpoints SET secret_sealed = (SELECT secret_sealed FROM webhook_endpoints WHERE id = $1) WHERE id = $2`,
		made.ID, given.ID); err != nil {
		t.Fatal(err)
	}
	if err := testWorker(t, pool, recv).Work(t.Context(), testJob(2, given.ID)); !errors.Is(err, errSecretUnreadable) {
		t.Errorf("delivery with another endpoint's secret = %v, want errSecretUnreadable", err)
	}
}

func TestAPlainSecretFromBeforeKeepsSigning(t *testing.T) {
	pool := testdb.Open(t)
	recv := newReceiver(t, http.StatusOK)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_endpoints (id, url, events, secret) VALUES ($1, $2, $3, $4)`,
		id, recv.srv.URL, Events, testSecret); err != nil {
		t.Fatal(err)
	}
	for i, step := range []string{"plain", "sealed"} {
		if err := testWorker(t, pool, recv).Work(t.Context(), testJob(int64(i+1), id)); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if h, body := recv.lastRequest(); h.Get("X-CMS-Signature") != hmacHex(testSecret, body) {
			t.Errorf("%s: signature is not the receiver's", step)
		}
		if n, err := testSecrets(t).SealStored(t.Context(), pool); err != nil || n != 1-i {
			t.Errorf("SealStored = %d, %v; want %d", n, err, 1-i)
		}
	}
	var plain string
	if err := pool.QueryRow(t.Context(), `SELECT secret FROM webhook_endpoints`).Scan(&plain); err != nil || plain != "" {
		t.Errorf("plain secret after sealing = %q, %v", plain, err)
	}
}

func TestRotationKeepsTheOldSecretSigningForADay(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	w := testWorker(t, pool, recv)
	delivery := int64(0)
	check := func(step, signs, next string) {
		t.Helper()
		delivery++
		if err := w.Work(t.Context(), testJob(delivery, e.ID)); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		h, body := recv.lastRequest()
		ts := h.Get("X-CMS-Timestamp")
		wantNext := ""
		if next != "" {
			wantNext = hmacHex(next, ts+".", body)
		}
		if h.Get("X-CMS-Signature") != hmacHex(signs, body) || h.Get("X-CMS-Timestamp-Signature") != hmacHex(signs, ts+".", body) ||
			h.Get("X-CMS-Timestamp-Signature-Next") != wantNext {
			t.Errorf("%s: headers %v do not have the expected signatures", step, h)
		}
	}
	check("before", testSecret, "")

	first, err := store.RotateSecret(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.PreviousSecretExpiresAt == nil || time.Until(*first.PreviousSecretExpiresAt).Round(time.Minute) != SecretOverlap {
		t.Errorf("the old secret ends at %v, want in %s", first.PreviousSecretExpiresAt, SecretOverlap)
	}
	check("rotated", testSecret, first.Secret)

	second, err := store.RotateSecret(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	check("rotated again", testSecret, second.Secret)

	if _, err := pool.Exec(t.Context(), `UPDATE webhook_endpoints SET previous_secret_expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	check("a day later", second.Secret, "")
	if got := endpoint(t, store); got.PreviousSecretExpiresAt != nil {
		t.Errorf("an overlap that ended still shows: %v", got.PreviousSecretExpiresAt)
	}
	if err := cleanUp(t.Context(), pool, LogRetention, LogPerEndpoint); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := pool.QueryRow(t.Context(), `SELECT previous_secret_sealed FROM webhook_endpoints`).Scan(&left); err != nil || left != "" {
		t.Errorf("replaced secret after the cleanup = %q, %v; want it gone", left, err)
	}
}

func TestRotationRepairsASecretSealedWithAnotherKey(t *testing.T) {
	for _, during := range []string{"no overlap", "an overlap"} {
		t.Run(during, func(t *testing.T) {
			pool := testdb.Open(t)
			recv := newReceiver(t, http.StatusOK)
			store := testStore(t, pool, true)
			e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			if during == "an overlap" {
				if _, err := store.RotateSecret(t.Context(), e.ID); err != nil {
					t.Fatal(err)
				}
			}
			other, err := NewSecrets("another session encryption key")
			if err != nil {
				t.Fatal(err)
			}
			w := &Worker{pool: pool, http: recv.srv.Client(), secrets: other}
			if err := w.Work(t.Context(), testJob(1, e.ID)); !errors.Is(err, errSecretUnreadable) || recv.hits.Load() != 0 {
				t.Fatalf("Work = %v after %d requests, want errSecretUnreadable before any", err, recv.hits.Load())
			}
			rotated, err := NewStore(pool, insertOnlyClient(t, pool), other, true).RotateSecret(t.Context(), e.ID)
			if err != nil || rotated.PreviousSecretExpiresAt != nil {
				t.Errorf("RotateSecret = %v, %v; want no overlap with a secret nobody can read", rotated.PreviousSecretExpiresAt, err)
			}
			if err := w.Work(t.Context(), testJob(2, e.ID)); err != nil {
				t.Errorf("Work after the rotation: %v", err)
			}
			if h, body := recv.lastRequest(); h.Get("X-CMS-Signature") != hmacHex(rotated.Secret, body) {
				t.Error("the delivery after the rotation is not signed with the new secret")
			}
		})
	}
}

func TestEndingTheOldSecretLeavesOnlyTheNewOne(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	rotated, err := store.RotateSecret(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // Without an old secret there is nothing to do.
		if err := store.EndPreviousSecret(t.Context(), e.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := endpoint(t, store); got.PreviousSecretExpiresAt != nil {
		t.Errorf("the old secret still ends at %v", got.PreviousSecretExpiresAt)
	}
	if err := testWorker(t, pool, recv).Work(t.Context(), testJob(1, e.ID)); err != nil {
		t.Fatal(err)
	}
	if h, body := recv.lastRequest(); h.Get("X-CMS-Signature") != hmacHex(rotated.Secret, body) || h.Get("X-CMS-Timestamp-Signature-Next") != "" {
		t.Errorf("headers = %v, want only the new secret's signatures", h)
	}
	if err := store.EndPreviousSecret(t.Context(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("EndPreviousSecret of no endpoint = %v, want ErrNotFound", err)
	}
}

func TestRepeatedFailuresSwitchAnEndpointOff(t *testing.T) {
	for _, tc := range []struct {
		name         string
		failures     int
		failingSince time.Duration
		status       int
		wantOn       bool
		wantFailures int
	}{
		{"tenth failure after two hours", 9, 2 * time.Hour, http.StatusInternalServerError, false, 10},
		{"tenth failure within a minute", 9, time.Minute, http.StatusInternalServerError, true, 10},
		{"second failure after two hours", 1, 2 * time.Hour, http.StatusInternalServerError, true, 2},
		{"success", 9, 2 * time.Hour, http.StatusOK, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			recv := newReceiver(t, tc.status)
			e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			if _, err := pool.Exec(t.Context(), `UPDATE webhook_endpoints SET failures = $1, failing_since = now() - make_interval(secs => $2)`,
				tc.failures, tc.failingSince.Seconds()); err != nil {
				t.Fatal(err)
			}
			work(t, testWorker(t, pool, recv), []*river.Job[DeliverArgs]{testJob(1, e.ID)})
			got := endpoint(t, store)
			if got.Enabled != tc.wantOn || !tc.wantOn && (got.DisabledReason != DisabledByFailing || got.DisabledAt == nil) {
				t.Errorf("endpoint = %+v, want on %v", got, tc.wantOn)
			}
			var failures int
			if err := pool.QueryRow(t.Context(), `SELECT failures FROM webhook_endpoints`).Scan(&failures); err != nil || failures != tc.wantFailures {
				t.Errorf("failures = %d, %v; want %d", failures, err, tc.wantFailures)
			}
		})
	}
}

func TestEventsWaitWhileAnEndpointIsOffAndAreSentOnceInOrder(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, Events...)
	if off, err := store.Disable(t.Context(), e.ID); err != nil || off.Enabled || off.DisabledReason != DisabledManually {
		t.Fatalf("Disable = %+v, %v", off, err)
	}
	names := []string{content.EventPublished, content.EventUpdated, content.EventUnpublished}
	for _, name := range names {
		event(t, pool, name, content.Entry{Slug: "hello", Lang: "en"})
	}
	w := testWorker(t, pool, recv)
	work(t, w, takeJobs(t, pool))
	if got := endpoint(t, store); recv.hits.Load() != 0 || got.Waiting != 3 {
		t.Fatalf("an endpoint that is off got %d requests and has %d waiting, want 0 and 3", recv.hits.Load(), got.Waiting)
	}

	if on, err := store.Enable(t.Context(), e.ID, true); err != nil || !on.Enabled || on.Waiting != 0 {
		t.Fatalf("Enable = %+v, %v", on, err)
	}
	if _, err := store.Enable(t.Context(), e.ID, true); err != nil {
		t.Fatal(err)
	}
	jobs := takeJobs(t, pool)
	got := []string{}
	for _, job := range jobs {
		got = append(got, job.Args.Event)
	}
	if !slices.Equal(got, names) {
		t.Errorf("queued %v after switching on twice, want %v once", got, names)
	}
	work(t, w, jobs)
	work(t, w, jobs) // River runs a job again when a server stops before it is marked done.
	if recv.hits.Load() != 3 {
		t.Errorf("receiver got %d requests, want 3", recv.hits.Load())
	}
	for _, d := range logged(t, store, Filter{}) {
		if d.Status != StatusDelivered || d.Attempts != 1 {
			t.Errorf("delivery = %+v, want delivered on the first attempt", d)
		}
	}
}

func TestSwitchingOnCanDropTheWaitingEvents(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	event(t, pool, content.EventPublished, content.Entry{Slug: "waits", Lang: "en"})
	work(t, testWorker(t, pool, recv), takeJobs(t, pool))
	event(t, pool, content.EventPublished, content.Entry{Slug: "still-queued", Lang: "en"})
	if _, err := store.Enable(t.Context(), e.ID, false); err != nil {
		t.Fatal(err)
	}
	// Switching on an endpoint that is on drops nothing.
	event(t, pool, content.EventPublished, content.Entry{Slug: "after", Lang: "en"})
	if _, err := store.Enable(t.Context(), e.ID, false); err != nil {
		t.Fatal(err)
	}
	work(t, testWorker(t, pool, recv), takeJobs(t, pool))
	if _, body := recv.lastRequest(); recv.hits.Load() != 1 || !strings.Contains(body, `"after"`) {
		t.Errorf("receiver got %d requests, the last with %s; want only the event after switching on", recv.hits.Load(), body)
	}
	if got := logged(t, store, Filter{Status: StatusDropped}); len(got) != 2 {
		t.Errorf("%d dropped deliveries, want 2", len(got))
	}
}

func TestDroppingTheWaitingEventsKeepsAQueuedTest(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	queued, err := store.Test(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enable(t.Context(), e.ID, false); err != nil {
		t.Fatal(err)
	}
	work(t, testWorker(t, pool, recv), takeJobs(t, pool))
	if h, _ := recv.lastRequest(); recv.hits.Load() != 1 || h.Get("X-CMS-Delivery") != fmt.Sprint(queued.ID) {
		t.Errorf("receiver got %d requests, the last for delivery %q; want only the test, %d", recv.hits.Load(), h.Get("X-CMS-Delivery"), queued.ID)
	}
	if got, err := store.Delivery(t.Context(), queued.ID); err != nil || got.Status != StatusDelivered {
		t.Errorf("logged test = %+v, %v; want delivered", got, err)
	}
}

func TestADroppedEventIsNotSentOnceTheLogForgetsIt(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusInternalServerError, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	w, retries := testWorker(t, pool, recv), takeJobs(t, pool)
	work(t, w, retries)
	dropEvents(t, store, e.ID)
	if err := cleanUp(t.Context(), pool, LogRetention, 0); err != nil {
		t.Fatal(err)
	}
	work(t, w, retries)
	if recv.hits.Load() != 1 {
		t.Errorf("receiver got %d requests, want only the one before the drop", recv.hits.Load())
	}
	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	work(t, w, retries)
	if got := endpoint(t, store); got.Waiting != 0 {
		t.Errorf("%d events wait after the drop, want 0", got.Waiting)
	}
}

func dropEvents(t *testing.T, store *Store, endpoint uuid.UUID) {
	t.Helper()
	if _, err := store.Disable(context.WithoutCancel(t.Context()), endpoint); err != nil {
		t.Error(err)
	}
	if _, err := store.Enable(context.WithoutCancel(t.Context()), endpoint, false); err != nil {
		t.Error(err)
	}
}

func TestADropDuringAnAttemptStands(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  int
		cleaned bool
		want    []string
	}{
		{"attempt fails", http.StatusInternalServerError, false, []string{StatusDropped}},
		{"attempt fails and the log forgot the delivery", http.StatusInternalServerError, true, []string{}},
		{"attempt succeeds", http.StatusOK, false, []string{StatusDelivered}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			var id uuid.UUID
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					dropEvents(t, store, id)
					if tc.cleaned {
						if err := cleanUp(context.Background(), pool, LogRetention, 0); err != nil {
							t.Error(err)
						}
					}
				}
				w.WriteHeader(tc.answer)
			}))
			t.Cleanup(srv.Close)
			id = createEndpoint(t, store, srv.URL, content.EventPublished).ID
			event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
			w, jobs := &Worker{pool: pool, http: srv.Client(), secrets: testSecrets(t)}, takeJobs(t, pool)
			work(t, w, jobs)
			got := []string{}
			for _, d := range logged(t, store, Filter{}) {
				got = append(got, d.Status)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("logged %v, want %v", got, tc.want)
			}
			work(t, w, jobs) // River's retry.
			if requests.Load() != 1 {
				t.Errorf("receiver got %d requests, want 1", requests.Load())
			}
		})
	}
}

func TestAJobFromBeforeTheLogWaitsAndIsSentOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	w, old := testWorker(t, pool, recv), []*river.Job[DeliverArgs]{testJob(9, e.ID)}
	work(t, w, old)
	if on, err := store.Enable(t.Context(), e.ID, true); err != nil || recv.hits.Load() != 0 {
		t.Fatalf("Enable = %+v, %v after %d requests, want none while off", on, err, recv.hits.Load())
	}
	work(t, w, append(takeJobs(t, pool), old...))
	got, err := store.Delivery(t.Context(), 9)
	if err != nil || got.Status != StatusDelivered || got.Attempts != 1 || recv.hits.Load() != 1 {
		t.Errorf("delivery = %+v, %v after %d requests, want it delivered once", got, err, recv.hits.Load())
	}
}

func TestARetriedJobFromBeforeTheLogKeepsItsDelivery(t *testing.T) {
	for _, dropped := range []bool{true, false} {
		t.Run(fmt.Sprintf("dropped %v", dropped), func(t *testing.T) {
			pool := testdb.Open(t)
			store := testStore(t, pool, true)
			recv := newReceiver(t, http.StatusInternalServerError, http.StatusOK)
			e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
			if _, err := insertOnlyClient(t, pool).Insert(t.Context(), testJob(0, e.ID).Args, nil); err != nil {
				t.Fatal(err)
			}
			w := testWorker(t, pool, recv)
			work(t, w, queuedJobs(t, pool))
			first, body := recv.lastRequest()
			requests, status := int32(2), []string{StatusDelivered}
			if dropped {
				dropEvents(t, store, e.ID)
				if err := cleanUp(t.Context(), pool, LogRetention, 0); err != nil {
					t.Fatal(err)
				}
				requests, status = 1, []string{}
			}
			work(t, w, queuedJobs(t, pool))
			if recv.hits.Load() != requests {
				t.Errorf("receiver got %d requests, want %d", recv.hits.Load(), requests)
			}
			if last, again := recv.lastRequest(); last.Get("X-CMS-Delivery") != first.Get("X-CMS-Delivery") || again != body {
				t.Errorf("the retry sent %s %s, want %s %s again", last.Get("X-CMS-Delivery"), again, first.Get("X-CMS-Delivery"), body)
			}
			got := []string{}
			for _, d := range logged(t, store, Filter{}) {
				got = append(got, d.Status)
			}
			if !slices.Equal(got, status) {
				t.Errorf("logged %v, want %v", got, status)
			}
		})
	}
}

func TestATestEventReachesAnEndpointThatIsOffAndCountsAsNoFailure(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusTeapot)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	queued, err := store.Test(t.Context(), e.ID)
	if err != nil || queued.Status != StatusPending {
		t.Fatalf("Test = %+v, %v", queued, err)
	}
	jobs := takeJobs(t, pool)
	if len(jobs) != 1 || jobs[0].MaxAttempts != 1 {
		t.Fatalf("queued %+v, want one job with one attempt", jobs)
	}
	work(t, testWorker(t, pool, recv), jobs)
	h, body := recv.lastRequest()
	if h.Get("X-CMS-Event") != EventTest || h.Get("X-CMS-Delivery") != fmt.Sprint(queued.ID) || strings.Contains(body, "entry_id") {
		t.Errorf("test request = %v %s", h, body)
	}
	got, err := store.Delivery(t.Context(), queued.ID)
	if err != nil || got.Status != StatusFailed || got.StatusCode == nil || *got.StatusCode != http.StatusTeapot || got.DurationMS == nil {
		t.Errorf("logged test = %+v, %v; want failed with 418", got, err)
	}
	if o := lastOutcome(t, pool, e.ID); o.at != nil {
		t.Errorf("a test changed the endpoint's last delivery: %+v", o)
	}
	if _, err := store.Test(t.Context(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Test of no endpoint = %v, want ErrNotFound", err)
	}
}

func TestRetrySendsTheSameDeliveryAgain(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusInternalServerError, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	event(t, pool, content.EventPublished, content.Entry{Slug: "hello", Lang: "en"})
	w := testWorker(t, pool, recv)
	jobs := takeJobs(t, pool)
	id := jobs[0].Args.DeliveryID
	work(t, w, jobs)
	if _, err := store.Retry(t.Context(), id); !errors.Is(err, db.ErrConflict) {
		t.Errorf("Retry of a delivery River still retries = %v, want a conflict", err)
	}
	firstHeader, firstBody := recv.lastRequest()
	if _, err := pool.Exec(t.Context(), `UPDATE webhook_deliveries SET status = 'failed'`); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Disable(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Retry(t.Context(), id); !errors.Is(err, errEndpointOff) {
		t.Errorf("Retry while the endpoint is off = %v, want errEndpointOff", err)
	}
	if _, err := store.Enable(t.Context(), e.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Retry(t.Context(), id); err != nil || got.Status != StatusPending {
		t.Fatalf("Retry = %+v, %v", got, err)
	}
	work(t, w, takeJobs(t, pool))
	h, body := recv.lastRequest()
	if recv.hits.Load() != 2 || h.Get("X-CMS-Delivery") != firstHeader.Get("X-CMS-Delivery") || body != firstBody {
		t.Errorf("retry sent %s %s, want %s %s again", h.Get("X-CMS-Delivery"), body, firstHeader.Get("X-CMS-Delivery"), firstBody)
	}
	if got, err := store.Delivery(t.Context(), id); err != nil || got.Status != StatusDelivered || got.Attempts != 2 || got.Error != "" {
		t.Errorf("after the retry = %+v, %v; want delivered on attempt 2", got, err)
	}
	if _, err := store.Retry(t.Context(), id+1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Retry of no delivery = %v, want ErrNotFound", err)
	}
}

func TestTestAndRetryRefusePrivateAddresses(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	recv := newReceiver(t, http.StatusOK)
	e := createEndpoint(t, store, recv.srv.URL, content.EventPublished)
	w := NewWorker(pool, nil, testSecrets(t), false)
	queued, err := store.Test(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"test", "retry"} {
		work(t, w, takeJobs(t, pool))
		got, err := store.Delivery(t.Context(), queued.ID)
		if err != nil || got.Status != StatusFailed || !strings.Contains(got.Error, "non-public address") {
			t.Errorf("%s = %+v, %v; want a refused address", step, got, err)
		}
		if _, err := store.Retry(t.Context(), queued.ID); err != nil {
			t.Fatal(err)
		}
	}
	if recv.hits.Load() != 0 {
		t.Errorf("receiver on loopback got %d requests, want 0", recv.hits.Load())
	}
}

func TestDeliveryDoesNotFollowARedirect(t *testing.T) {
	pool := testdb.Open(t)
	target := newReceiver(t, http.StatusOK)
	redirect := httptest.NewTLSServer(http.RedirectHandler(target.srv.URL, http.StatusTemporaryRedirect))
	t.Cleanup(redirect.Close)
	e := createEndpoint(t, testStore(t, pool, true), redirect.URL, content.EventPublished)
	for i, private := range []bool{false, true} {
		w := NewWorker(pool, nil, testSecrets(t), private)
		// The redirecting server is on loopback too, so only the policy of the
		// worker's own client is kept.
		w.http.Transport = redirect.Client().Transport
		err := w.Work(t.Context(), testJob(int64(i+1), e.ID))
		if err == nil || !strings.Contains(err.Error(), "307") || target.hits.Load() != 0 {
			t.Errorf("private addresses %v: Work = %v with %d requests at the redirect target, want a 307 failure and 0", private, err, target.hits.Load())
		}
	}
}

func TestTheLogKeepsAShortResponseWithoutTheSecret(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<script>\x00\xff" + testSecret + strings.Repeat("é", responseKept)))
	}))
	t.Cleanup(srv.Close)
	e := createEndpoint(t, store, srv.URL, content.EventPublished)
	w := &Worker{pool: pool, http: srv.Client(), secrets: testSecrets(t)}
	work(t, w, []*river.Job[DeliverArgs]{testJob(7, e.ID)})
	got, err := store.Delivery(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	body := *got.ResponseBody
	if !strings.HasPrefix(body, "<script>[secret]é") || len(body) > responseKept || len(body) < responseKept-4 {
		t.Errorf("kept %d bytes of the response, starting %.40q", len(body), body)
	}
}

func TestADeletedEndpointEndsItsDeliveries(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, true)
	var id uuid.UUID
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if _, err := store.Delete(context.Background(), id); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	id = createEndpoint(t, store, srv.URL, content.EventPublished).ID
	w := &Worker{pool: pool, http: srv.Client(), secrets: testSecrets(t)}
	if err := w.Work(t.Context(), testJob(1, id)); err != nil {
		t.Errorf("Work while the endpoint is deleted = %v, want nil so River does not retry", err)
	}
	if got := logged(t, store, Filter{}); len(got) != 0 {
		t.Errorf("log of a deleted endpoint = %+v", got)
	}
}

func TestCleanUpLimitsTheLogByAgeAndCount(t *testing.T) {
	pool := testdb.Open(t)
	store := testStore(t, pool, false)
	busy := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	quiet := createEndpoint(t, store, "https://b.example.test/hook", content.EventPublished)
	if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status, created_at)
		SELECT n, CASE WHEN n = 1 THEN $2::uuid ELSE $1::uuid END, 'entry.published', '{}',
			CASE WHEN n IN (3, 4) THEN 'pending' ELSE 'delivered' END, now() - CASE WHEN n = 3 THEN interval '31 days' ELSE interval '1 day' END
		FROM generate_series(1, 8) n`, busy.ID, quiet.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO river_job (kind, args, max_attempts) VALUES ('webhook_delivery', '{"delivery_id": 4}', 10)`); err != nil {
		t.Fatal(err)
	}
	if err := cleanUp(t.Context(), pool, LogRetention, 2); err != nil {
		t.Fatal(err)
	}
	got := []int64{}
	for _, d := range logged(t, store, Filter{}) {
		got = append(got, d.ID)
	}
	// 3 is too old, 2, 5 and 6 are past the newest two, and 4 is still queued.
	if want := []int64{8, 7, 4, 1}; !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}
