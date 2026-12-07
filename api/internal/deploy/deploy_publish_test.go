package deploy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedTags(t *testing.T, pool *pgxpool.Pool, tags ...string) {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := RecordTagsTx(context.Background(), tx, tags); err != nil {
		t.Fatalf("record tags: %v", err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerDrainsPendingTagsExactlyOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	suffix := uuid.NewString()[:8]
	want := []string{"entry:" + suffix, "list:post:en", "site"}
	seedTags(t, pool, want[0], want[1], want[2], want[0])

	var events []PublishEvent
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		events = append(events, event)
		return nil
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("first work: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("publisher events = %d, want 1", len(events))
	}
	if !reflect.DeepEqual(events[0].Tags, want) {
		t.Fatalf("published tags = %#v, want %#v", events[0].Tags, want)
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_publish_tags`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending tags after drain = %d, want 0", pending)
	}

	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "retry"}}); err != nil {
		t.Fatalf("second work: %v", err)
	}
	if len(events) != 2 || len(events[1].Tags) != 0 {
		t.Fatalf("second drain events = %#v; tags were not drained exactly once", events)
	}
}

func TestWorkerRestoresDrainedTagsForRetry(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	tag := "entry:retry-" + uuid.NewString()[:8]
	seedTags(t, pool, tag)

	attempts := 0
	var events [][]string
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		attempts++
		events = append(events, append([]string{}, event.Tags...))
		if attempts == 1 {
			return errors.New("temporary publisher failure")
		}
		return nil
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("first work succeeded, want publisher error")
	}
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("retry work: %v", err)
	}
	if len(events) != 2 || !reflect.DeepEqual(events[0], []string{tag}) || !reflect.DeepEqual(events[1], []string{tag}) {
		t.Fatalf("retry events = %#v, want the drained tag on both attempts", events)
	}
}

func TestWorkerSnoozesWhenTagsArriveDuringRun(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	first := "entry:first-" + uuid.NewString()[:8]
	second := "entry:second-" + uuid.NewString()[:8]
	seedTags(t, pool, first)

	var runs [][]string
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		runs = append(runs, append([]string{}, event.Tags...))
		if len(runs) == 1 {
			_, err := pool.Exec(ctx, `INSERT INTO pending_publish_tags (tag) VALUES ($1)`, second)
			return err
		}
		return nil
	}))
	err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Fatalf("first work error = %v, want JobSnooze", err)
	}
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("second work: %v", err)
	}
	if len(runs) != 2 || !reflect.DeepEqual(runs[0], []string{first}) || !reflect.DeepEqual(runs[1], []string{second}) {
		t.Fatalf("runs = %#v, want first then second tag", runs)
	}
}

func TestWebhookPublisherSendsSignedTags(t *testing.T) {
	type call struct {
		body      map[string]any
		signature string
	}
	calls := make(chan call, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("decode webhook body: %v", err)
		}
		mac := hmac.New(sha256.New, []byte("secret"))
		mac.Write(body)
		calls <- call{body: decoded, signature: r.Header.Get("X-CMS-Signature")}
		if r.Header.Get("X-CMS-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("bad webhook signature %q", r.Header.Get("X-CMS-Signature"))
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	publisher := NewWebhookPublisher(Settings{HookURL: server.URL, HookSecret: "secret"})
	event := PublishEvent{Reason: "content_changed", Tags: []string{"entry:1", "site"}, ChangedAt: time.Now()}
	if err := publisher.Publish(context.Background(), event); err != nil {
		t.Fatalf("publish webhook: %v", err)
	}
	select {
	case got := <-calls:
		tags, ok := got.body["tags"].([]any)
		if !ok || len(tags) != 2 || tags[0] != "entry:1" || tags[1] != "site" {
			t.Fatalf("webhook tags = %#v, want entry:1 and site", got.body["tags"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("webhook was not called")
	}
}

func TestDrainPendingTagsConcurrentlyReturnsEachTagOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	suffix := uuid.NewString()[:8]
	seedTags(t, pool, "entry:a-"+suffix, "entry:b-"+suffix, "entry:c-"+suffix)

	type result struct {
		tags []string
		err  error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			tags, _, err := drainPendingTags(ctx, pool)
			results <- result{tags: tags, err: err}
		}()
	}
	seen := map[string]int{}
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("concurrent drain: %v", got.err)
		}
		for _, tag := range got.tags {
			seen[tag]++
		}
	}
	if len(seen) != 3 {
		t.Fatalf("drained tag set = %#v, want 3 distinct tags", seen)
	}
	for tag, count := range seen {
		if count != 1 {
			t.Fatalf("tag %s returned %d times", tag, count)
		}
	}
}
