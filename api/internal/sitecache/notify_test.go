package sitecache

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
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
