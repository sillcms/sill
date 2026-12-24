package content_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

type failingPublishNotifier struct {
	fail atomic.Bool
}

func (n *failingPublishNotifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...deploy.Change) error {
	if n.fail.Load() {
		return errors.New("publish hook unavailable")
	}
	return deploy.RecordPublicChangeTx(ctx, tx, tags, changes...)
}

// A static site can still show a field that is admin-only now, so a failed
// publication is tried again without waiting for another start.
func TestModelPublicationIsTriedUntilItSucceeds(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	notifier := &failingPublishNotifier{}
	notifier.fail.Store(true)
	store := content.NewStore(pool, notifier).WithModel(siteModel(t))
	if err := store.NoteModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	failures := 0
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		store.KeepPublishingModelChange(ctx, time.Millisecond, func(error) {
			if failures++; failures == 2 {
				notifier.fail.Store(false)
			}
		})
	}()
	pending := true
	for pending && ctx.Err() == nil {
		if err := pool.QueryRow(t.Context(), `SELECT pending FROM published_content_model`).Scan(&pending); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	<-ended
	if pending || failures != 2 {
		t.Fatalf("still to publish = %v after %d failures, want a success after 2", pending, failures)
	}
}

// An older server that restarts during a rolling deployment makes its model the
// published one again. When it stops, the newer server has to take over, or it
// would leave every static build to a server that is gone.
func TestARunningServerTakesOverFromOneThatStopped(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	notify := &testdb.Notifier{}
	older := content.NewStore(pool, &testdb.Notifier{}).WithModel(siteModel(t, model.Text("cost_center")))
	newModel := siteModel(t, model.Text("cost_center").AdminOnly())
	newer := content.NewStore(pool, notify).WithModel(newModel)
	step := func(name string, run func(context.Context) error) {
		t.Helper()
		if err := run(t.Context()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	quietFor := func(d time.Duration) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE published_content_model SET seen_at = seen_at - make_interval(secs => $1)`, d.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	step("the newer server starts", newer.NoteModelChange)
	step("the newer server publishes", newer.PublishModelChange)
	step("the older server restarts", older.NoteModelChange)
	step("the older server publishes", older.PublishModelChange)
	notify.Reset()

	for range 3 { // Six minutes in which the older server still confirms its model.
		quietFor(2 * time.Minute)
		step("the older server runs", older.PublishModelChange)
		step("the newer server runs", newer.PublishModelChange)
	}
	if calls := notify.Calls(); len(calls) != 0 {
		t.Errorf("the newer server published %v while the older one still runs", calls)
	}

	// After a database outage every record is stale. The server that kept it
	// confirms it within a minute, whoever comes back first.
	quietFor(10 * time.Minute)
	step("the newer server is back first", newer.PublishModelChange)
	step("the newer server runs", newer.PublishModelChange)
	step("the older server is back", older.PublishModelChange)
	step("the newer server runs", newer.PublishModelChange)
	quietFor(4 * time.Minute)
	step("the newer server runs", newer.PublishModelChange)
	step("the newer server runs", newer.PublishModelChange)
	if calls := notify.Calls(); len(calls) != 0 {
		t.Errorf("the newer server published %v right after an outage", calls)
	}

	for range 3 {
		step("the newer server runs on", newer.PublishModelChange)
	}
	if calls := notify.Calls(); len(calls) != 1 {
		t.Errorf("the newer server published %v after the older one stopped, want the site once", calls)
	}
	var hash string
	if err := pool.QueryRow(t.Context(), `SELECT hash FROM published_content_model`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if want := newModel.Manifest().ModelHash; hash != want {
		t.Errorf("published model = %s, want the newer one %s", hash, want)
	}

	// A takeover does not shorten the wait before the next one.
	notify.Reset()
	step("the older server restarts again", older.NoteModelChange)
	quietFor(10 * time.Minute)
	step("the newer server is back first after an outage", newer.PublishModelChange)
	if calls := notify.Calls(); len(calls) != 0 {
		t.Errorf("the newer server published %v at once after an earlier takeover", calls)
	}
}

func TestAFailedTakeoverIsTriedAgainAtTheNextCall(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &failingPublishNotifier{}
	notifier.fail.Store(true)
	store := content.NewStore(pool, notifier).WithModel(siteModel(t))
	if _, err := pool.Exec(t.Context(), `INSERT INTO published_content_model (hash, pending, seen_at) VALUES ('gone', false, now() - interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	var err error
	for range 3 {
		err = store.PublishModelChange(t.Context())
	}
	if err == nil {
		t.Fatal("the third call published, want its takeover to fail")
	}
	notifier.fail.Store(false)
	if err := store.PublishModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := pool.QueryRow(t.Context(), `SELECT hash FROM published_content_model`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if want := siteModel(t).Manifest().ModelHash; hash != want {
		t.Errorf("published model = %s after the next call, want %s", hash, want)
	}
}

// During a rolling deployment the old server can still be trying when the new
// one has published. Its model must not take the newer one's place.
func TestAnOlderServerCannotPublishOverANewerModel(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	oldNotify, newNotify := &failingPublishNotifier{}, &testdb.Notifier{}
	oldNotify.fail.Store(true)
	oldModel, newModel := siteModel(t, model.Text("cost_center")), siteModel(t, model.Text("cost_center").AdminOnly())
	older := content.NewStore(pool, oldNotify).WithModel(oldModel)
	newer := content.NewStore(pool, newNotify).WithModel(newModel)

	if err := older.NoteModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := older.PublishModelChange(t.Context()); err == nil {
		t.Fatal("the older server published, want its first try to fail")
	}
	if err := newer.NoteModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := newer.PublishModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Still failing: a publication by the older server would be an error here.
	if err := older.PublishModelChange(t.Context()); err != nil {
		t.Errorf("the older server tried to publish again: %v", err)
	}
	var hash string
	if err := pool.QueryRow(t.Context(), `SELECT hash FROM published_content_model`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if want := newModel.Manifest().ModelHash; hash != want {
		t.Errorf("published model = %s, want the newer one %s", hash, want)
	}
	if n := len(newNotify.Calls()); n != 1 {
		t.Errorf("the newer model was published %d times, want 1", n)
	}
}

type blockingPublishNotifier struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (n *blockingPublishNotifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...deploy.Change) error {
	n.calls.Add(1)
	n.entered <- struct{}{}
	select {
	case <-n.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return deploy.RecordPublicChangeTx(ctx, tx, tags, changes...)
}

func TestConcurrentModelPublishesAreSerialized(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	notifier := &blockingPublishNotifier{entered: make(chan struct{}, 2), release: make(chan struct{})}
	m := siteModel(t)
	firstStore := content.NewStore(pool, notifier).WithModel(m)
	secondStore := content.NewStore(pool, notifier).WithModel(m)
	if err := firstStore.NoteModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	first := make(chan error, 1)
	go func() { first <- firstStore.PublishModelChange(ctx) }()
	select {
	case <-notifier.entered:
	case err := <-first:
		t.Fatalf("first publication = %v before it reached the notifier", err)
	case <-ctx.Done():
		t.Fatal("the first publication did not reach the notifier")
	}
	second := make(chan error, 1)
	go func() { second <- secondStore.PublishModelChange(ctx) }()

	state := "timed out before it either waited or overlapped"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if notifier.calls.Load() == 2 {
			state = "overlapped inside the publication decision"
			break
		}
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%published_content_model%')`).Scan(&waiting); err == nil && waiting {
			state = "waited on the record"
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(notifier.release)
	for _, ch := range []chan error{first, second} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("PublishModelChange: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("PublishModelChange did not finish")
		}
	}
	if state != "waited on the record" {
		t.Fatalf("concurrent publication %s, want the second to wait on the record", state)
	}
	if calls := notifier.calls.Load(); calls != 1 {
		t.Fatalf("publication calls = %d, want 1", calls)
	}
}
