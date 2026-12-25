package settings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

func TestCacheLifetimesRoundTrip(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	put := func(lifetimes map[cachelifetime.Kind]*int) Settings {
		t.Helper()
		notify.Reset()
		got, err := store.Put(ctx, uuid.Nil, Input{CacheLifetimeSeconds: lifetimes})
		if err != nil {
			t.Fatal(err)
		}
		if tags := notify.Tags(); !slices.Equal(tags, []string{"site"}) {
			t.Fatalf("notified tags = %v, want site", tags)
		}
		return got
	}
	check := func(when string, got Settings, want cachelifetime.Seconds) {
		t.Helper()
		if !maps.Equal(got.CacheLifetimeSeconds, want) {
			t.Fatalf("%s: put returned %v, want %v", when, got.CacheLifetimeSeconds, want)
		}
		read, err := store.Get(ctx)
		if err != nil || !maps.Equal(read.CacheLifetimeSeconds, want) {
			t.Fatalf("%s: get = %v, %v, want %v", when, read.CacheLifetimeSeconds, err, want)
		}
		public, err := store.Public(ctx)
		if err != nil || !maps.Equal(public.CacheLifetimes, want) {
			t.Fatalf("%s: the front door reads %v, %v, want %v", when, public.CacheLifetimes, err, want)
		}
	}

	empty, err := store.Get(ctx)
	if err != nil || empty.CacheLifetimeSeconds == nil || len(empty.CacheLifetimeSeconds) != 0 {
		t.Fatalf("without a settings row = %#v, %v, want an empty object", empty.CacheLifetimeSeconds, err)
	}
	saved := cachelifetime.Seconds{cachelifetime.Entries: 86400, cachelifetime.Feeds: 0}
	check("save", put(map[cachelifetime.Kind]*int{cachelifetime.Entries: new(86400), cachelifetime.Feeds: new(0)}), saved)
	check("a save without the field", put(nil), saved)
	check("null for a kind", put(map[cachelifetime.Kind]*int{cachelifetime.Entries: nil, cachelifetime.Feeds: new(0)}), cachelifetime.Seconds{cachelifetime.Feeds: 0})
	check("an empty object", put(map[cachelifetime.Kind]*int{}), cachelifetime.Seconds{})
}

func TestCacheLifetimeLimits(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	for _, tc := range []struct {
		name    string
		kind    cachelifetime.Kind
		seconds *int
	}{
		{"below zero", cachelifetime.Entries, new(-1)},
		{"over a day", cachelifetime.Search, new(86401)},
		{"unknown kind", "media", new(60)},
		{"unknown kind set to null", "posts", nil},
		{"kind without a setting", cachelifetime.Unpurgeable, new(60)},
		{"kind without a setting, set to null", cachelifetime.Unpurgeable, nil},
	} {
		_, err := store.Put(t.Context(), uuid.Nil, Input{CacheLifetimeSeconds: map[cachelifetime.Kind]*int{tc.kind: tc.seconds}})
		var v ValidationError
		if want := "cache_lifetime_seconds." + string(tc.kind); !errors.As(err, &v) || v.Field != want {
			t.Errorf("%s: %v, want a validation error on %s", tc.name, err, want)
		}
	}
	if got, err := store.Get(t.Context()); err != nil || len(got.CacheLifetimeSeconds) != 0 {
		t.Errorf("after refused saves = %v, %v, want nothing saved", got.CacheLifetimeSeconds, err)
	}
}

func TestCacheLifetimeDefaultsFollowPageCacheTTL(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	for _, tc := range []struct {
		pageTTL                            time.Duration
		home, entries, publicAPI, redirect int
	}{
		{0, 300, 3600, 60, 300},
		{90 * time.Second, 90, 90, 60, 300},
	} {
		store.PageTTL = tc.pageTTL
		for name, read := range map[string]func() (Settings, error){
			"get": func() (Settings, error) { return store.Get(t.Context()) },
			"put": func() (Settings, error) { return store.Put(t.Context(), uuid.Nil, Input{}) },
		} {
			got, err := read()
			d := got.CacheLifetimeDefaultSeconds
			if err != nil || d[cachelifetime.Home] != tc.home || d[cachelifetime.Entries] != tc.entries ||
				d[cachelifetime.PublicAPI] != tc.publicAPI || d[cachelifetime.Redirects] != tc.redirect {
				t.Errorf("%s with PAGE_CACHE_TTL %s: defaults %v, %v, want %+v", name, tc.pageTTL, d, err, tc)
			}
			if _, ok := d[cachelifetime.Unpurgeable]; ok || len(d) != 9 {
				t.Errorf("%s: defaults list %d kinds, want the 9 that can be set", name, len(d))
			}
		}
	}
}

func TestPublicSettingsTellTheFrontDoorAboutLanguagesAndPurging(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	addGerman(t, pool)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	public, err := store.Public(t.Context())
	if err != nil || !slices.Contains(public.LanguageRoots, "/de/") || !slices.Contains(public.LanguageRoots, "/") || public.CDNPurgeOff {
		t.Fatalf("public = roots %v, purge off %v, %v; want /de/ and /, purging on", public.LanguageRoots, public.CDNPurgeOff, err)
	}
	if len(public.Languages) != 0 {
		t.Errorf("languages without settings of their own = %v, want none listed", public.Languages)
	}

	if _, err := store.Put(t.Context(), uuid.Nil, Input{}); err != nil {
		t.Fatal(err)
	}
	store.CDNTest = func(context.Context) error { return nil }
	if _, err := store.SetCDNPurge(t.Context(), uuid.New(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = false WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	public, err = store.Public(t.Context())
	if err != nil || slices.Contains(public.LanguageRoots, "/de/") || !slices.Contains(public.LanguageRoots, "/") || !public.CDNPurgeOff {
		t.Errorf("public = roots %v, purge off %v, %v; want / without /de/, purging off", public.LanguageRoots, public.CDNPurgeOff, err)
	}
}

// startServers returns the settings snapshot of n servers, each with a purge
// listener of its own on channel.
func startServers(ctx context.Context, t *testing.T, n int, store *Store, channel string, checkInterval time.Duration) []*Cache {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	var servers sync.WaitGroup
	t.Cleanup(func() { cancel(); servers.Wait() })
	var caches []*Cache
	for range n {
		cache, err := NewCache(ctx, store)
		if err != nil {
			t.Fatal(err)
		}
		listener := &sitecache.NotifyListener{
			Pool: store.pool, Store: sitecache.NewMemoryStore(1 << 20), Settings: cache, CheckInterval: checkInterval, Channel: channel,
		}
		servers.Go(func() { _ = listener.Run(ctx) })
		caches = append(caches, cache)
	}
	return caches
}

// Two servers read a saved lifetime from their own snapshot, also when the
// broadcast about the save reaches neither.
func TestEveryServerFollowsASavedLifetime(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	caches := startServers(ctx, t, 2, store, "settings_test_"+strings.ReplaceAll(uuid.NewString(), "-", "")[:12], 20*time.Millisecond)
	if _, err := store.Put(ctx, uuid.Nil, Input{CacheLifetimeSeconds: map[cachelifetime.Kind]*int{cachelifetime.Entries: new(120)}}); err != nil {
		t.Fatal(err)
	}
	for i, cache := range caches {
		for {
			if public, err := cache.Public(ctx); err == nil && public.CacheLifetimes[cachelifetime.Entries] == 120 {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("server %d still has the old lifetime", i+1)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// The switch purges nothing, so without a message of its own a server would
// give a CDN that is no longer purged the long lifetimes until its next reload.
func TestEveryServerFollowsTheCDNPurgeSwitchAtOnce(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	store.CDNTest = func(context.Context) error { return nil }
	ctx := t.Context()
	caches := startServers(ctx, t, 2, store, "", time.Hour)
	const listening = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = 'LISTEN "sitecache_purge"'`
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := store.pool.QueryRow(ctx, listening).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == len(caches) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d servers listen", n, len(caches))
		}
	}
	for _, on := range []bool{false, true} {
		if _, err := store.SetCDNPurge(ctx, uuid.New(), on); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for i, cache := range caches {
			for {
				if public, err := cache.Public(ctx); err == nil && public.CDNPurgeOff == !on {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("purging switched to %v: server %d still has the old setting", on, i+1)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
}

// Only hand-written SQL or a database restored from another version can store
// such a value. The server has to start with it, and the settings screen has to
// load and replace it.
func TestUnreadableStoredLifetimeFallsBackToTheDefault(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	logs := captureLogs(t)
	for _, value := range []string{`"1h"`, `1.5`, `99999999999999999999`, `null`} {
		t.Run(value, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `INSERT INTO site_settings (id, cache_lifetime_seconds) VALUES (true, $1)
				ON CONFLICT (id) DO UPDATE SET cache_lifetime_seconds = EXCLUDED.cache_lifetime_seconds`,
				`{"entries": `+value+`, "feeds": 60}`); err != nil {
				t.Fatal(err)
			}
			want := cachelifetime.Seconds{cachelifetime.Feeds: 60}
			cache, err := NewCache(ctx, store)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if public, _ := cache.Public(ctx); !maps.Equal(public.CacheLifetimes, want) {
				t.Errorf("the front door reads %v, want %v", public.CacheLifetimes, want)
			}
			if got, err := store.Get(ctx); err != nil || !maps.Equal(got.CacheLifetimeSeconds, want) {
				t.Errorf("get = %v, %v, want %v", got.CacheLifetimeSeconds, err, want)
			}
			if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
				t.Errorf("saving another setting: %v", err)
			}
			got, err := store.Put(ctx, uuid.Nil, Input{CacheLifetimeSeconds: map[cachelifetime.Kind]*int{cachelifetime.Entries: new(120)}})
			if want := (cachelifetime.Seconds{cachelifetime.Entries: 120}); err != nil || !maps.Equal(got.CacheLifetimeSeconds, want) {
				t.Errorf("repair = %v, %v, want %v", got.CacheLifetimeSeconds, err, want)
			}
		})
	}
	if n := strings.Count(logs.String(), "event=settings.cache_lifetimes_invalid"); n != 1 {
		t.Errorf("%d warnings, want one for the whole process:\n%s", n, logs.String())
	}
}
