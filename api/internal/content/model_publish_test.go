package content_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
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

func TestPublishModelWorkerRetriesAFailedPublication(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	notifier := &failingPublishNotifier{}
	notifier.fail.Store(true)
	store := content.NewStore(pool, notifier).WithModel(siteModel(t))
	worker := content.NewPublishModelWorker(store)

	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	err := worker.Work(t.Context(), &river.Job[content.PublishModelArgs]{})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Fatalf("first Work error = %T %v, want a retry snooze", err, err)
	}
	if !strings.Contains(logs.String(), "content.model_change_publish_failed") {
		t.Fatalf("failure log = %q, want the failed publication logged", logs.String())
	}
	notifier.fail.Store(false)
	if err := worker.Work(t.Context(), &river.Job[content.PublishModelArgs]{}); err != nil {
		t.Fatalf("retried Work: %v", err)
	}
	var published bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag LIKE 'model:%')`).Scan(&published); err != nil {
		t.Fatal(err)
	}
	if !published {
		t.Fatal("the retry did not record the model publication")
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
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	first := make(chan error, 1)
	go func() { first <- firstStore.PublishModelChange(ctx) }()
	<-notifier.entered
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
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err == nil && waiting {
			state = "waited on the transaction lock"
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
	if state != "waited on the transaction lock" {
		t.Fatalf("concurrent publication %s, want the second to wait on the transaction lock", state)
	}
	if calls := notifier.calls.Load(); calls != 1 {
		t.Fatalf("publication calls = %d, want 1", calls)
	}
}
