package sitecache

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// twoRedisInstances opens two stores on one server, as two API instances would.
func twoRedisInstances(t *testing.T) (*RedisStore, *RedisStore) {
	t.Helper()
	server := miniredis.RunT(t)
	open := func() *RedisStore {
		store, err := OpenStore("redis", 0, "redis://"+server.Addr())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store.(*RedisStore)
	}
	return open(), open()
}

func TestRedisStoreSharesEntriesAcrossInstances(t *testing.T) {
	a, b := twoRedisInstances(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	want := Entry{
		Body:      []byte("<h1>hi</h1>"),
		Header:    map[string][]string{"Content-Type": {"text/html"}},
		Tags:      []string{"entry:1", "site"},
		ETag:      `"abc"`,
		StoredAt:  now,
		ExpiresAt: now.Add(time.Minute),
	}
	if err := a.Set(ctx, "/hello/", want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := b.Get(ctx, "/hello/")
	if err != nil || !ok {
		t.Fatalf("instance b get = ok %v err %v, want the entry instance a stored", ok, err)
	}
	if string(got.Body) != string(want.Body) || got.ETag != want.ETag || got.Header["Content-Type"][0] != "text/html" ||
		!got.ExpiresAt.Equal(want.ExpiresAt) || got.Purged || len(got.Tags) != 2 {
		t.Fatalf("instance b got %+v, want %+v", got, want)
	}

	if err := b.Delete(ctx, "/hello/"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.Get(ctx, "/hello/"); ok {
		t.Fatal("entry still served by instance a after instance b deleted it")
	}
}

func TestRedisStorePurgeKeepsStaleCopy(t *testing.T) {
	a, b := twoRedisInstances(t)
	ctx := t.Context()
	if err := a.Set(ctx, "/one/", Entry{Body: []byte("1"), Tags: []string{"entry:1"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Set(ctx, "/two/", Entry{Body: []byte("2"), Tags: []string{"entry:2"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.PurgeTags(ctx, []string{"entry:1"}); err != nil {
		t.Fatal(err)
	}
	one, ok, err := a.Get(ctx, "/one/")
	if err != nil || !ok || !one.Purged || string(one.Body) != "1" {
		t.Fatalf("purged entry = %+v ok %v err %v, want a purged stale copy", one, ok, err)
	}
	if two, _, _ := a.Get(ctx, "/two/"); two.Purged {
		t.Fatal("purge of entry:1 also purged /two/")
	}
	if generation, _ := a.Generation(ctx); generation != 1 {
		t.Fatalf("generation = %d after one purge, want 1", generation)
	}
}

func TestRedisStoreRenderThatRacedAPurgeIsStale(t *testing.T) {
	a, b := twoRedisInstances(t)
	ctx := t.Context()
	generation, err := a.Generation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Instance b purges while instance a is still rendering.
	if err := b.PurgeTags(ctx, []string{"entry:1"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Set(ctx, "/one/", Entry{Body: []byte("old"), Tags: []string{"entry:1"}, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := b.Get(ctx, "/one/"); !got.Purged {
		t.Fatal("a render that started before the purge was stored as fresh")
	}

	// A later purge must not resurrect it, and a render after the purge is fresh.
	generation, _ = a.Generation(ctx)
	if err := a.Set(ctx, "/one/", Entry{Body: []byte("new"), Tags: []string{"entry:1"}, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := b.Get(ctx, "/one/"); got.Purged || string(got.Body) != "new" {
		t.Fatalf("render after the purge = %+v, want fresh", got)
	}
}

func TestOpenStoreRedisURLErrorHidesPassword(t *testing.T) {
	_, err := OpenStore("redis", 0, "redis://:hunter2@host:notaport")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("OpenStore error = %v, want an error without the password", err)
	}
}

func TestRedisStorePurgeStateNeverExpires(t *testing.T) {
	server := miniredis.RunT(t)
	store, err := NewRedisStore("redis://" + server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1"), Tags: []string{"entry:1", "site"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeTags(ctx, []string{"entry:1"}); err != nil {
		t.Fatal(err)
	}
	// volatile-lru evicts only keys with an expiry; the purge state has none.
	for _, key := range []string{"gen", "purges"} {
		if ttl := server.TTL(redisPrefix + key); ttl != 0 {
			t.Fatalf("%s has expiry %v, want none so eviction cannot drop it", key, ttl)
		}
	}
	if got, _, _ := store.Get(ctx, "/one/"); !got.Purged {
		t.Fatal("entry read fresh after its tag was purged")
	}
}

func TestRedisStorePurgeFloorCoversDroppedRecords(t *testing.T) {
	server := miniredis.RunT(t)
	store, err := NewRedisStore("redis://" + server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.purgeLimit = 2
	ctx := t.Context()
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1"), Tags: []string{"entry:1"}}); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"entry:1", "entry:2", "entry:3", "entry:4"} {
		if err := store.PurgeTags(ctx, []string{tag}); err != nil {
			t.Fatal(err)
		}
	}
	if members, _ := server.ZMembers(redisPrefix + "purges"); len(members) != 2 {
		t.Fatalf("purge records = %v, want the newest 2", members)
	}
	if got, _, _ := store.Get(ctx, "/one/"); !got.Purged {
		t.Fatal("entry read fresh after its purge record was dropped")
	}
	generation, _ := store.Generation(ctx)
	if err := store.Set(ctx, "/two/", Entry{Body: []byte("2"), Tags: []string{"entry:1"}, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := store.Get(ctx, "/two/"); got.Purged {
		t.Fatal("entry rendered after the floor read as purged")
	}
}

// silentServer accepts connections and never answers, like a hung Redis.
func silentServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	return listener.Addr().String()
}

func TestRedisStoreHungServerIsAMissWithinTheBudget(t *testing.T) {
	store, err := OpenStore("redis", 0, "redis://"+silentServer(t))
	if err != nil {
		t.Fatalf("OpenStore = %v, want no error: a cache outage must not stop startup", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	start := time.Now()
	if _, ok, err := store.Get(ctx, "/one/"); err == nil || ok {
		t.Fatalf("get = ok %v err %v, want an error", ok, err)
	}
	if elapsed := time.Since(start); elapsed > redisOpTimeout+300*time.Millisecond {
		t.Fatalf("get took %v, want at most about %v", elapsed, redisOpTimeout)
	}

	// Calls right after a failure skip Redis instead of waiting again.
	start = time.Now()
	if _, err := store.Generation(ctx); !errors.Is(err, errRedisPaused) {
		t.Fatalf("generation err = %v, want errRedisPaused", err)
	}
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1")}); !errors.Is(err, errRedisPaused) {
		t.Fatalf("set err = %v, want errRedisPaused", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("paused calls took %v, want no wait", elapsed)
	}
}

func TestRedisStoreUnreachableServerDoesNotStopStartup(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	store, err := OpenStore("redis", 0, "redis://"+addr)
	if err != nil {
		t.Fatalf("OpenStore = %v, want no error", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, ok, err := store.Get(t.Context(), "/one/"); err == nil || ok {
		t.Fatalf("get = ok %v err %v, want an error the front door treats as a miss", ok, err)
	}
}
