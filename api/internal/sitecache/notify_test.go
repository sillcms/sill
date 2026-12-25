package sitecache

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

var (
	notifyMigrateOnce sync.Once
	notifyMigrateErr  error
)

func notifyTestPool(t *testing.T) *pgxpool.Pool {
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
	notifyMigrateOnce.Do(func() { notifyMigrateErr = db.Migrate(ctx, pool) })
	if notifyMigrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", notifyMigrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestNotifyPurgeReachesEveryStoreInstance(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	first := NewMemoryStore(1 << 20)
	second := NewMemoryStore(1 << 20)
	now := time.Now()
	entry := Entry{
		Body: []byte("cached"), Header: map[string][]string{"Content-Type": {"text/html"}}, Tags: []string{"entry:shared"},
		ETag: `"x"`, StoredAt: now, ExpiresAt: now.Add(time.Minute),
	}
	for i, store := range []*MemoryStore{first, second} {
		if err := store.Set(context.Background(), "/shared/", entry); err != nil {
			t.Fatalf("seed store %d: %v", i, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, store := range []*MemoryStore{first, second} {
		listener := &NotifyListener{Pool: pool, Store: store, Channel: channel}
		go func() { _ = listener.Run(ctx) }()
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := NotifyPurge(ctx, pool, channel, []string{"entry:shared"}); err != nil {
			t.Fatalf("notify purge: %v", err)
		}
		firstEntry, firstOK, _ := first.Get(context.Background(), "/shared/")
		secondEntry, secondOK, _ := second.Get(context.Background(), "/shared/")
		if firstOK && secondOK && firstEntry.Purged && secondEntry.Purged {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	firstEntry, firstOK, _ := first.Get(context.Background(), "/shared/")
	secondEntry, secondOK, _ := second.Get(context.Background(), "/shared/")
	t.Fatalf("purge did not reach both instances: first %+v/%v second %+v/%v", firstEntry, firstOK, secondEntry, secondOK)
}

func TestCachePublisherPurgesPublicAPIEntries(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	store := NewMemoryStore(1 << 20)
	now := time.Now()
	entry := Entry{
		Body: []byte(`{"data":[]}`), Header: map[string][]string{"Content-Type": {"application/json"}}, Tags: []string{publicAPITag},
		ETag: `"api"`, StoredAt: now, ExpiresAt: now.Add(time.Minute),
	}
	if err := store.Set(context.Background(), "/api/public/v1/languages", entry); err != nil {
		t.Fatalf("seed store: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener := &NotifyListener{Pool: pool, Store: store, Channel: channel}
	go func() { _ = listener.Run(ctx) }()
	publisher := CachePublisher{Pool: pool, Channel: channel}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{"entry:changed"}}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		cached, ok, _ := store.Get(context.Background(), "/api/public/v1/languages")
		if ok && cached.Purged {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	cached, ok, _ := store.Get(context.Background(), "/api/public/v1/languages")
	t.Fatalf("public API cache entry was not purged: %+v/%v", cached, ok)
}

func TestRedirectCacheReloadsOnPurgeNotification(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	token := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	source := "/redirect-source-" + token + "/"
	target := "/redirect-target-" + token + "/"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	redirectStore := redirects.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	redirectCache, err := NewRedirectCache(ctx, redirectStore)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "origin page")
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:    origin.URL,
		Cache:     NewMemoryStore(1 << 20),
		Redirects: redirectCache,
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if status, _, _ := request(t, app, http.MethodGet, source, nil); status != http.StatusOK {
		t.Fatalf("initial status = %d, want origin 200 before the redirect exists", status)
	}

	listener := &NotifyListener{Pool: pool, Store: NewMemoryStore(1 << 20), Channel: channel, Redirects: redirectCache}
	go func() { _ = listener.Run(ctx) }()
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, $3, 301)`,
		uuid.New(), source, target); err != nil {
		t.Fatalf("insert redirect: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := NotifyPurge(ctx, pool, channel, []string{"redirects"}); err != nil {
			t.Fatalf("notify purge: %v", err)
		}
		status, header, _ := request(t, app, http.MethodGet, source, nil)
		if status == http.StatusMovedPermanently && header.Get("Location") == target {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("new redirect did not take effect after the purge notification")
}

type orderLog struct {
	mu     sync.Mutex
	events []string
}

func (o *orderLog) add(event string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, event)
}

func (o *orderLog) snapshot() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.events...)
}

type orderedStore struct {
	*MemoryStore
	log *orderLog
}

func (s orderedStore) PurgeTags(ctx context.Context, tags []string) error {
	s.log.add("purge")
	return s.MemoryStore.PurgeTags(ctx, tags)
}

type orderedReloader struct{ log *orderLog }

func (r orderedReloader) Reload(context.Context) error {
	r.log.add("settings")
	return nil
}

func TestSettingsReloadBeforePagesArePurged(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := &orderLog{}
	listener := &NotifyListener{
		Pool: pool, Channel: channel,
		Store:    orderedStore{MemoryStore: NewMemoryStore(1 << 20), log: log},
		Settings: orderedReloader{log: log},
	}
	go func() { _ = listener.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := NotifyPurge(ctx, pool, channel, []string{"site"}); err != nil {
			t.Fatalf("notify purge: %v", err)
		}
		if events := log.snapshot(); len(events) >= 2 {
			if events[0] != "settings" || events[1] != "purge" {
				t.Fatalf("events = %v, want settings reloaded before the purge", events)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("listener did not handle the purge notification")
}

type flakyReloader struct {
	log      *orderLog
	failures int
}

func (r *flakyReloader) Reload(context.Context) error {
	if r.failures > 0 {
		r.failures--
		r.log.add("settings failed")
		return errors.New("database blip")
	}
	r.log.add("settings")
	return nil
}

func TestFailedSettingsReloadIsRetriedBeforeThePurge(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := &orderLog{}
	listener := &NotifyListener{
		Pool: pool, Channel: channel,
		Store:    orderedStore{MemoryStore: NewMemoryStore(1 << 20), log: log},
		Settings: &flakyReloader{log: log, failures: 2},
	}
	go func() { _ = listener.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := NotifyPurge(ctx, pool, channel, []string{"site"}); err != nil {
			t.Fatalf("notify purge: %v", err)
		}
		if events := log.snapshot(); slices.Contains(events, "purge") {
			want := []string{"settings failed", "settings failed", "settings", "purge"}
			if len(events) < len(want) || !slices.Equal(events[:len(want)], want) {
				t.Fatalf("events = %v, want %v", events, want)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("listener did not purge after the settings reload recovered")
}

type countingReloader struct {
	mu sync.Mutex
	n  int
}

func (r *countingReloader) Reload(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	return nil
}

func (r *countingReloader) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

func TestSettingsReloadAfterListenerReconnects(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	listenQuery := `LISTEN "` + channel + `"`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The first connect finds this purge and reloads the settings for it.
	if _, err := deploy.RecordPurge(ctx, pool, "site"); err != nil {
		t.Fatalf("record purge: %v", err)
	}
	settings := &countingReloader{}
	listener := &NotifyListener{Pool: pool, Channel: channel, Store: NewMemoryStore(1 << 20), Settings: settings}
	go func() { _ = listener.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`, listenQuery).Scan(&n); err != nil {
			t.Fatalf("find listener: %v", err)
		}
		if n == 1 && settings.count() == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener connections = %d and settings reloads = %d, want 1 of each", n, settings.count())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`, listenQuery); err != nil {
		t.Fatalf("drop listener connection: %v", err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if settings.count() > 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("settings were not reloaded after the listener reconnected")
}

type flakyPurgeStore struct {
	*MemoryStore
	failures int
	calls    int
}

func (s *flakyPurgeStore) PurgeTags(ctx context.Context, tags []string) error {
	s.calls++
	if s.calls <= s.failures {
		return errors.New("cache server down")
	}
	return s.MemoryStore.PurgeTags(ctx, tags)
}

func TestPurgeWithRetryKeepsTheNotificationUntilThePurgeLands(t *testing.T) {
	waits := purgeRetryWaits
	purgeRetryWaits = []time.Duration{time.Millisecond}
	t.Cleanup(func() { purgeRetryWaits = waits })
	store := &flakyPurgeStore{MemoryStore: NewMemoryStore(1 << 20), failures: 3}
	ctx := t.Context()
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1"), Tags: []string{"entry:1"}}); err != nil {
		t.Fatal(err)
	}
	reported := 0
	if err := purgeWithRetry(ctx, store, []string{"entry:1"}, func(error) { reported++ }); err != nil {
		t.Fatal(err)
	}
	if store.calls != 4 || reported != 1 {
		t.Fatalf("calls = %d reported = %d, want 4 calls and the first failure reported once", store.calls, reported)
	}
	if got, _, _ := store.Get(ctx, "/one/"); !got.Purged {
		t.Fatal("entry still fresh after the retried purge")
	}
}
