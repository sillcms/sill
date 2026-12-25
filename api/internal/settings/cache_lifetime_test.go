package settings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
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
		kind    cachelifetime.Kind
		seconds int
	}{
		{cachelifetime.Entries, -1},
		{cachelifetime.Search, 86401},
		{"media", 60},
		{cachelifetime.Unpurgeable, 60},
	} {
		_, err := store.Put(t.Context(), uuid.Nil, Input{CacheLifetimeSeconds: map[cachelifetime.Kind]*int{tc.kind: &tc.seconds}})
		var v ValidationError
		if want := "cache_lifetime_seconds." + string(tc.kind); !errors.As(err, &v) || v.Field != want {
			t.Errorf("%s = %d: %v, want a validation error on %s", tc.kind, tc.seconds, err, want)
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
	if _, err := pool.Exec(t.Context(), `UPDATE site_settings SET cdn_purge_enabled = false`); err != nil {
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

// Two servers read a saved lifetime from their own snapshot, also when the
// broadcast about the save reaches neither.
func TestEveryServerFollowsASavedLifetime(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var caches []*Cache
	for range 2 {
		cache, err := NewCache(ctx, store)
		if err != nil {
			t.Fatal(err)
		}
		listener := &sitecache.NotifyListener{
			Pool: pool, Store: sitecache.NewMemoryStore(1 << 20), Settings: cache, CheckInterval: 20 * time.Millisecond,
			Channel: "settings_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = listener.Run(ctx)
		}()
		t.Cleanup(func() { cancel(); <-done })
		caches = append(caches, cache)
	}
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
