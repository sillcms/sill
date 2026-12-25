package sitecache

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"gocms/api/internal/deploy"
)

// redisBackend opens RedisStores that share one backing server, as two API
// instances would, and inspects that server's raw state.
type redisBackend struct {
	open func(t *testing.T) *RedisStore
	// purgeRecords counts the tags that keep a purge record.
	purgeRecords func(t *testing.T) int
	// expiry returns key's (without the store prefix) time to live, or 0
	// when it never expires.
	expiry func(t *testing.T, key string) time.Duration
}

// fakeBackend serves every store from one fakeRedis.
func fakeBackend(t *testing.T) (redisBackend, *fakeRedis) {
	t.Helper()
	fake := newFakeRedis()
	return redisBackend{
		open: func(*testing.T) *RedisStore { return newRedisStore(fake) },
		purgeRecords: func(*testing.T) int {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			return len(fake.zsets[redisPrefix+"purges"])
		},
		expiry: func(_ *testing.T, key string) time.Duration {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			return time.Duration(fake.expires[redisPrefix+key]) * time.Second
		},
	}, fake
}

// realBackend serves every store from the Redis at TEST_REDIS_URL under a key
// prefix of its own, deleted when the test ends. It skips without the URL.
// Locally: docker run --rm -p 6379:6379 redis:7, then
// TEST_REDIS_URL=redis://localhost:6379/15 go test -p 1 ./internal/sitecache/.
func realBackend(t *testing.T) redisBackend {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	options, err := redis.ParseURL(url)
	if err != nil {
		// The parse error quotes the URL, password included.
		t.Fatal("parse TEST_REDIS_URL: not a valid Redis URL")
	}
	client := redis.NewClient(options)
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(t.Context()).Err(); err != nil {
		t.Fatalf("reach TEST_REDIS_URL: %v", err)
	}
	prefix := "sill:test:" + uuid.NewString() + ":"
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		var keys []string
		iter := client.Scan(ctx, 0, prefix+"*", 100).Iterator()
		for iter.Next(ctx) {
			keys = append(keys, iter.Val())
		}
		if err := iter.Err(); err != nil {
			t.Errorf("list test keys for cleanup: %v", err)
			return
		}
		if len(keys) > 0 {
			if err := client.Del(ctx, keys...).Err(); err != nil {
				t.Errorf("delete test keys: %v", err)
			}
		}
	})
	return redisBackend{
		open: func(t *testing.T) *RedisStore {
			store, err := NewRedisStore(url)
			if err != nil {
				t.Fatal(err)
			}
			store.prefix = prefix
			t.Cleanup(func() { _ = store.Close() })
			return store
		},
		purgeRecords: func(t *testing.T) int {
			n, err := client.ZCard(t.Context(), prefix+"purges").Result()
			if err != nil {
				t.Fatal(err)
			}
			return int(n)
		},
		expiry: func(t *testing.T, key string) time.Duration {
			ttl, err := client.TTL(t.Context(), prefix+key).Result()
			if err != nil {
				t.Fatal(err)
			}
			return max(ttl, 0)
		},
	}
}

// redisStoreCases hold the cache behaviour that lives partly in the Lua
// scripts. They run against the fake on every test run and against a real
// Redis in TestRedisStoreAgainstRedis, which keeps the fake honest.
var redisStoreCases = []struct {
	name string
	run  func(t *testing.T, backend redisBackend)
}{
	{"SharesEntriesAcrossInstances", testRedisSharesEntriesAcrossInstances},
	{"PurgeKeepsStaleCopy", testRedisPurgeKeepsStaleCopy},
	{"RenderThatRacedAPurgeIsStale", testRedisRenderThatRacedAPurgeIsStale},
	{"PurgeStateNeverExpires", testRedisPurgeStateNeverExpires},
	{"KeepsEntryUntilItExpires", testRedisKeepsEntryUntilItExpires},
	{"PurgeFloorCoversDroppedRecords", testRedisPurgeFloorCoversDroppedRecords},
	{"AppliesDurablePurgeGenerations", testRedisAppliesDurablePurgeGenerations},
	{"AppliesPurgeGenerationsInBatches", testRedisAppliesPurgeGenerationsInBatches},
}

func TestRedisStore(t *testing.T) {
	for _, tc := range redisStoreCases {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := fakeBackend(t)
			tc.run(t, backend)
		})
	}
}

// TestRedisStoreAgainstRedis is the integration test: the same cases against
// the Redis at TEST_REDIS_URL. It skips when the variable is unset.
func TestRedisStoreAgainstRedis(t *testing.T) {
	if os.Getenv("TEST_REDIS_URL") == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	for _, tc := range redisStoreCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.run(t, realBackend(t))
		})
	}
}

func testRedisSharesEntriesAcrossInstances(t *testing.T, backend redisBackend) {
	a, b := backend.open(t), backend.open(t)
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

func testRedisPurgeKeepsStaleCopy(t *testing.T, backend redisBackend) {
	a, b := backend.open(t), backend.open(t)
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
	if err != nil || !ok || !one.Purged || string(one.Body) != "1" || one.Tags != nil {
		t.Fatalf("purged entry = %+v ok %v err %v, want a purged stale copy without tags", one, ok, err)
	}
	if two, _, _ := a.Get(ctx, "/two/"); two.Purged {
		t.Fatal("purge of entry:1 also purged /two/")
	}
	if generation, _ := a.Generation(ctx); generation != 1 {
		t.Fatalf("generation = %d after one purge, want 1", generation)
	}

	if err := a.Set(ctx, "/three/", Entry{Body: []byte("3"), Purged: true, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	if three, _, _ := b.Get(ctx, "/three/"); !three.Purged {
		t.Fatal("entry stored purged read back fresh")
	}
}

func testRedisRenderThatRacedAPurgeIsStale(t *testing.T, backend redisBackend) {
	a, b := backend.open(t), backend.open(t)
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

func testRedisPurgeStateNeverExpires(t *testing.T, backend redisBackend) {
	store := backend.open(t)
	ctx := t.Context()
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1"), Tags: []string{"entry:1", "site"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeTags(ctx, []string{"entry:1"}); err != nil {
		t.Fatal(err)
	}
	// volatile-lru evicts only keys with an expiry; the purge state has none.
	for _, key := range []string{"gen", "purges"} {
		if backend.expiry(t, key) != 0 {
			t.Fatalf("%s has an expiry, want none so eviction cannot drop it", key)
		}
	}
	if ttl := backend.expiry(t, "e:/one/"); ttl <= redisRetention-time.Minute || ttl > redisRetention {
		t.Fatalf("entry expires in %v, want about %v", ttl, redisRetention)
	}
	if got, _, _ := store.Get(ctx, "/one/"); !got.Purged {
		t.Fatal("entry read fresh after its tag was purged")
	}
}

// An entry fresh for longer than redisRetention, a resized image, is kept
// until it expires rather than dropped after a day.
func testRedisKeepsEntryUntilItExpires(t *testing.T, backend redisBackend) {
	store := backend.open(t)
	now := time.Now()
	if err := store.Set(t.Context(), "/image", Entry{Body: []byte("webp"), StoredAt: now, ExpiresAt: now.Add(imageCacheTTL)}); err != nil {
		t.Fatal(err)
	}
	if ttl := backend.expiry(t, "e:/image"); ttl <= imageCacheTTL-time.Minute || ttl > imageCacheTTL {
		t.Fatalf("entry expires in %v, want about %v", ttl, imageCacheTTL)
	}
}

func testRedisPurgeFloorCoversDroppedRecords(t *testing.T, backend redisBackend) {
	store := backend.open(t)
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
	if n := backend.purgeRecords(t); n != 2 {
		t.Fatalf("purge records = %d, want the newest 2", n)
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

func testRedisAppliesDurablePurgeGenerations(t *testing.T, backend redisBackend) {
	store := backend.open(t)
	ctx := t.Context()
	if err := store.applyPurgeGenerations(ctx, []deploy.PurgeGeneration{{Tag: "entry:1", Generation: 42}}); err != nil {
		t.Fatal(err)
	}
	if generation, _ := store.Generation(ctx); generation != 42 {
		t.Fatalf("generation = %d, want the applied durable generation 42", generation)
	}
	if err := store.Set(ctx, "/old/", Entry{Body: []byte("old"), Tags: []string{"entry:1"}, Generation: 41}); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "/new/", Entry{Body: []byte("new"), Tags: []string{"entry:1"}, Generation: 42}); err != nil {
		t.Fatal(err)
	}
	if entry, _, _ := store.Get(ctx, "/old/"); !entry.Purged {
		t.Fatal("render before durable generation 42 is fresh")
	}
	if entry, _, _ := store.Get(ctx, "/new/"); entry.Purged {
		t.Fatal("render at durable generation 42 is purged")
	}

	if err := store.applyPurgeGenerations(ctx, []deploy.PurgeGeneration{{Tag: "entry:2", Generation: 40}}); err != nil {
		t.Fatal(err)
	}
	if generation, _ := store.Generation(ctx); generation != 42 {
		t.Fatalf("generation = %d after an older purge, want 42", generation)
	}
}

func testRedisAppliesPurgeGenerationsInBatches(t *testing.T, backend redisBackend) {
	store := backend.open(t)
	ctx := t.Context()
	// One more record than a batch holds, plus the ones applying skips.
	purges := []deploy.PurgeGeneration{{Tag: "", Generation: 9000}, {Tag: "entry:zero", Generation: 0}}
	for i := 1; i <= redisPurgeBatch+1; i++ {
		purges = append(purges, deploy.PurgeGeneration{Tag: "entry:" + strconv.Itoa(i), Generation: uint64(i)}) //nolint:gosec // i is positive
	}
	if err := store.applyPurgeGenerations(ctx, purges); err != nil {
		t.Fatal(err)
	}
	if n := backend.purgeRecords(t); n != redisPurgeBatch+1 {
		t.Fatalf("purge records = %d, want %d", n, redisPurgeBatch+1)
	}
	want := uint64(redisPurgeBatch + 1)
	if generation, _ := store.Generation(ctx); generation != want {
		t.Fatalf("generation = %d, want %d from the last batch", generation, want)
	}
	last := "entry:" + strconv.Itoa(redisPurgeBatch+1)
	if err := store.Set(ctx, "/last/", Entry{Body: []byte("x"), Tags: []string{last}, Generation: want - 1}); err != nil {
		t.Fatal(err)
	}
	if entry, _, _ := store.Get(ctx, "/last/"); !entry.Purged {
		t.Fatalf("entry tagged %s read fresh, want the second batch applied", last)
	}
}

func TestRedisStoreFailurePausesCalls(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisStore(fake)
	ctx := t.Context()
	fake.setErr(errors.New("connection refused"))
	if _, ok, err := store.Get(ctx, "/one/"); err == nil || ok {
		t.Fatalf("get = ok %v err %v, want the failure", ok, err)
	}
	if got := store.failureCount(); got != 1 {
		t.Fatalf("failures = %d, want 1", got)
	}
	if got := store.PurgeGate().minimum(); got != purgeGateBlocked {
		t.Fatalf("gate minimum = %d after a failure, want blocked", got)
	}

	fake.setErr(nil)
	before, _ := fake.counts()
	if _, err := store.Generation(ctx); !errors.Is(err, errRedisPaused) {
		t.Fatalf("generation err = %v, want errRedisPaused", err)
	}
	if err := store.Set(ctx, "/one/", Entry{Body: []byte("1")}); !errors.Is(err, errRedisPaused) {
		t.Fatalf("set err = %v, want errRedisPaused", err)
	}
	if after, _ := fake.counts(); after != before {
		t.Fatalf("paused calls sent %d commands, want none", after-before)
	}
	if got := store.failureCount(); got != 1 {
		t.Fatalf("failures = %d after paused calls, want still 1", got)
	}
}

func TestRedisStoreMissAndCancelDoNotPause(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisStore(fake)
	if _, ok, err := store.Get(t.Context(), "/missing/"); err != nil || ok {
		t.Fatalf("get = ok %v err %v, want a plain miss", ok, err)
	}
	if generation, err := store.Generation(t.Context()); err != nil || generation != 0 {
		t.Fatalf("generation = %d err %v on an empty server, want 0", generation, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.Get(ctx, "/one/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("get err = %v with a cancelled context, want context.Canceled", err)
	}
	if got := store.failureCount(); got != 0 {
		t.Fatalf("failures = %d, want 0: a miss or the caller's cancellation is not a Redis failure", got)
	}
	if err := store.Set(t.Context(), "/one/", Entry{Body: []byte("1")}); err != nil {
		t.Fatalf("set after a miss and a cancel = %v, want no pause", err)
	}
}

func TestRedisStoreSendsEachScriptOnce(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisStore(fake)
	ctx := t.Context()
	for range 3 {
		if err := store.Set(ctx, "/one/", Entry{Body: []byte("1")}); err != nil {
			t.Fatal(err)
		}
	}
	if _, evals := fake.counts(); evals != 1 {
		t.Fatalf("full script sends = %d for three sets, want 1 then EVALSHA", evals)
	}
}

func TestRedisStoreCorruptEntryIsAnError(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisStore(fake)
	fake.hashes[redisPrefix+"e:/bad/"] = map[string]string{"d": "not gob", "p": "0", "g": "0", "t": ""}
	if _, ok, err := store.Get(t.Context(), "/bad/"); err == nil || ok {
		t.Fatalf("get = ok %v err %v, want a decode error", ok, err)
	}
}

func TestOpenStoreRedisURLErrorHidesPassword(t *testing.T) {
	_, err := OpenStore("redis", 0, "redis://:hunter2@host:notaport")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("OpenStore error = %v, want an error without the password", err)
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

func TestRedisPurgeWithoutListenerIsReconciledAtStartup(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cache := newRedisStore(newFakeRedis())
	ctx := t.Context()
	tag := "entry:no-listener-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := cache.Set(ctx, "/withdrawn/", Entry{Body: []byte("old"), Tags: []string{tag}}); err != nil {
		t.Fatal(err)
	}

	// The notification is emitted before any listener connects, so PostgreSQL
	// does not retain it. The durable generation is the only copy that survives.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return deploy.RecordTagsTx(ctx, tx, []string{tag})
	}); err != nil {
		t.Fatalf("record publish: %v", err)
	}
	publisher := CachePublisher{Pool: pool, Channel: channel}
	if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{tag}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	generation, err := deploy.LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatalf("read published generation: %v", err)
	}

	listenerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener := &NotifyListener{Pool: pool, Store: cache, Channel: channel, PurgeGate: cache.PurgeGate()}
	go func() { _ = listener.Run(listenerCtx) }()
	deadline := time.Now().Add(5 * time.Second)
	for cache.PurgeGate().minimum() == purgeGateBlocked {
		if time.Now().After(deadline) {
			t.Fatal("listener did not finish the startup reconciliation")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := cache.PurgeGate().minimum(); got != generation {
		t.Fatalf("gate minimum = %d after reconciliation, want the durable generation %d", got, generation)
	}
	entry, ok, err := cache.Get(ctx, "/withdrawn/")
	if err != nil || !ok {
		t.Fatalf("get = ok %v err %v, want the retained entry", ok, err)
	}
	if !entry.Purged {
		t.Fatal("entry published while no listener was connected is still fresh after startup reconciliation")
	}
}

func TestRedisPurgeDuringOutageIsNotFreshAfterRecovery(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	server := newFakeRedis()
	cache := newRedisStore(server)

	renders := 0
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		renders++
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "entry:withdrawn")
		_, _ = fmt.Fprintf(w, "render %d", renders)
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{Origin: origin.URL, Cache: cache, PurgeGate: cache.PurgeGate(), Timeout: time.Second, CacheTTL: time.Minute})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	status, _, firstBody := request(t, app, http.MethodGet, "/withdrawn/", nil)
	if status != http.StatusOK {
		t.Fatalf("first status = %d, want 200", status)
	}

	waits := purgeRetryWaits
	purgeRetryWaits = []time.Duration{time.Hour}
	t.Cleanup(func() { purgeRetryWaits = waits })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed := make(chan error, 1)
	listener := &NotifyListener{
		Pool: pool, Store: cache, Channel: channel, PurgeGate: cache.PurgeGate(),
		OnError: func(err error) {
			select {
			case failed <- err:
			default:
			}
		},
	}
	go func() { _ = listener.Run(ctx) }()
	listenQuery := `LISTEN "` + channel + `"`
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`, listenQuery).Scan(&n); err != nil {
			t.Fatalf("find listener: %v", err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listener did not start listening")
		}
		time.Sleep(20 * time.Millisecond)
	}

	server.setErr(errors.New("connection refused"))
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return deploy.RecordTagsTx(ctx, tx, []string{"entry:withdrawn"})
	}); err != nil {
		t.Fatalf("record publish: %v", err)
	}
	publisher := CachePublisher{Pool: pool, Channel: channel}
	if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{"entry:withdrawn"}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case err := <-failed:
		if err == nil {
			t.Fatal("listener reported a nil purge failure")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener did not fail the purge while Redis was down")
	}
	server.setErr(nil)
	// The first failure pauses Redis calls for redisPause. The request after
	// that pause must still render again because the purge retry is not due.
	time.Sleep(redisPause + 100*time.Millisecond)

	status, _, body := request(t, app, http.MethodGet, "/withdrawn/", nil)
	if status != http.StatusOK {
		t.Fatalf("second status = %d, want 200", status)
	}
	if string(body) == string(firstBody) {
		t.Fatalf("served %q from before the publish after Redis recovered", body)
	}
}
