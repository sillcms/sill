package sitecache

import (
	"context"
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

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/languages"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

// livePages are the pages of publishedOrigin that a publish of the entry "due"
// changes, one address or more of every kind that a publish can change.
var livePages = []string{
	"/", "/blog/", "/blog/page/2/", "/category/news/", "/rss-en.xml", "/sitemap-en.xml", "/llms.txt", "/AGENTS.md",
	"/search/?q=due", "/api/public/v1/entries?lang=en",
}

// publishedOrigin draws every page from the database as it is now, with the
// tags web/src/lib/cache-tags.ts gives it: the entry "due" and its Markdown copy
// at their own addresses, and at all others which of de and en are active and
// which entries are published.
func publishedOrigin(t *testing.T, pool *pgxpool.Pool, due, news uuid.UUID, down *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var state string
		var published bool
		if err := pool.QueryRow(r.Context(), `SELECT
				(SELECT string_agg(code, ' ' ORDER BY code) FROM languages WHERE active AND code IN ('de', 'en')) || ':' ||
					COALESCE((SELECT string_agg(slug, ' ' ORDER BY slug) FROM entries WHERE status = 'published'), ''),
				EXISTS (SELECT 1 FROM entries WHERE id = $1 AND status = 'published')`, due).Scan(&state, &published); err != nil {
			t.Error(err)
		}
		contentType, tags := "text/html; charset=utf-8", "list:post:en, lang:en, site"
		switch path := r.URL.Path; {
		case path == "/due/" || path == "/due.md":
			if !published {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			tags = fmt.Sprintf("entry:%s, group:%s, lang:en, site", due, due)
		case path == "/de/other/":
			tags = "entry:other, group:other, lang:de, site"
		case path == "/category/news/":
			tags = "term:" + news.String() + ", " + tags
		case path == "/rss-en.xml":
			contentType = "application/rss+xml; charset=utf-8"
		case strings.HasSuffix(path, ".xml"):
			contentType = "application/xml; charset=utf-8"
		case strings.HasSuffix(path, ".txt"), strings.HasSuffix(path, ".md"):
			contentType = "text/plain; charset=utf-8"
		case strings.HasPrefix(path, "/api/"):
			contentType, tags = "application/json", ""
		case path == "/search/":
			tags = ""
			w.Header().Set("Cache-Control", "no-store")
		}
		w.Header().Set("Content-Type", contentType)
		if tags != "" {
			w.Header().Set("X-Cache-Tags", tags)
		}
		_, _ = fmt.Fprint(w, state)
	})
}

// A page may be fresh for an hour or more, so every change has to reach the
// stored copy of each kind, also when the broadcast that announces it is lost.
// The renderer is down while the change arrives: a purged copy must not be shown
// even then, and a page the change does not touch must be.
func TestEachKindFollowsAPublishBeforeItsLifetimeEnds(t *testing.T) {
	for _, tc := range []struct {
		name      string
		broadcast bool
	}{
		{"broadcast", true},
		{"lost broadcast", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			notifier := &testdb.Notifier{}
			entries := content.NewStore(pool, notifier)
			langs := languages.NewStore(pool, notifier)
			testdb.RemoveLanguages(t, pool, "de")
			t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
			if _, err := langs.Create(ctx, languages.Input{Code: "de", Name: "Deutsch"}); err != nil {
				t.Fatal(err)
			}
			notifier.Reset()
			due, news, author := uuid.New(), uuid.New(), testdb.User(t, pool, "author")
			if _, err := pool.Exec(ctx, `INSERT INTO entries
				(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
				VALUES ($1, 'post', 'due', 'en', $1, 'scheduled', 'Due', now() - interval '1 minute', $2, $2)`, due, author); err != nil {
				t.Fatal(err)
			}

			var down atomic.Bool
			origin := httptest.NewServer(publishedOrigin(t, pool, due, news, &down))
			t.Cleanup(origin.Close)
			cache := NewMemoryStore(1 << 20)
			var clock atomic.Int64
			clock.Store(time.Now().UnixNano())
			app, err := NewApp(Config{
				Origin: origin.URL, APIOrigin: origin.URL, Cache: cache, Timeout: time.Second,
				Now: func() time.Time { return time.Unix(0, clock.Load()) },
			})
			if err != nil {
				t.Fatal(err)
			}

			channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			listener := &NotifyListener{Pool: pool, Store: cache, Channel: channel, CheckInterval: time.Hour}
			if !tc.broadcast {
				listener.CheckInterval = 20 * time.Millisecond
			}
			startListener(t, pool, listener)

			// arrives announces what the last change recorded and waits until the
			// purge reaches the blog's stored copy.
			arrives := func(change string) {
				t.Helper()
				if tc.broadcast {
					if err := (CachePublisher{Pool: pool, Channel: channel}).Publish(ctx, deploy.PublishEvent{Tags: notifier.Tags()}); err != nil {
						t.Fatal(err)
					}
				}
				notifier.Reset()
				waitFor(t, change+": the purge did not reach the page cache", func() bool {
					entry, ok, err := cache.Get(ctx, "/blog/")
					return err == nil && ok && entry.Purged
				})
			}
			expect := func(when, want string, paths ...string) {
				t.Helper()
				for _, path := range paths {
					if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusOK || string(body) != want {
						t.Errorf("%s: %s = %d %q, want 200 %q", when, path, status, body, want)
					}
				}
			}
			refuse := func(when string, paths ...string) {
				t.Helper()
				for _, path := range paths {
					if status, _, body := request(t, app, http.MethodGet, path, nil); status == http.StatusOK {
						t.Errorf("%s: %s = 200 %q from before the change", when, path, body)
					}
				}
			}

			entryPages := []string{"/due/", "/due.md"}
			expect("before the scheduled publish", "de en:", slices.Concat(livePages, []string{"/de/other/"})...)
			refuse("before the scheduled publish", entryPages...)

			down.Store(true)
			if err := scheduler.NewWorker(pool, notifier).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
				t.Fatal(err)
			}
			arrives("scheduled publish")
			refuse("scheduled publish, renderer down", livePages...)
			// The copy ran out and nothing purged it: it covers the outage.
			clock.Add(int64(2 * time.Hour))
			expect("scheduled publish, renderer down", "de en:", "/de/other/")
			down.Store(false)
			expect("scheduled publish", "de en:due", slices.Concat(livePages, entryPages)...)

			down.Store(true)
			if _, err := entries.SetStatus(ctx, due, "draft"); err != nil {
				t.Fatal(err)
			}
			arrives("unpublish")
			refuse("unpublish, renderer down", slices.Concat(livePages, entryPages)...)
			down.Store(false)
			expect("unpublish", "de en:", livePages...)
			refuse("unpublish", entryPages...)

			expect("before the language is turned off", "de en:", "/de/other/")
			down.Store(true)
			off := false
			if _, err := langs.Update(ctx, "de", languages.Update{Active: &off}); err != nil {
				t.Fatal(err)
			}
			arrives("language off")
			everyPage := slices.Concat(livePages, []string{"/de/other/"})
			refuse("language off, renderer down", everyPage...)
			down.Store(false)
			expect("language off", "en:", everyPage...)
		})
	}
}

// startListener runs l until the test ends and returns once it listens and has
// applied the purges recorded before, so none of them reaches a page the test
// stores later.
func startListener(t *testing.T, pool *pgxpool.Pool, l *NotifyListener) {
	t.Helper()
	recordPurgedTags(t, pool, "before-start")
	if err := l.Store.Set(t.Context(), "/before-start/", Entry{Tags: []string{"before-start"}, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = l.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, "the listener did not start", func() bool {
		entry, ok, err := l.Store.Get(ctx, "/before-start/")
		return err == nil && ok && entry.Purged
	})
}

func waitFor(t *testing.T, failure string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
	}
}

// Every store type is checked: Redis keeps the durable generations itself, but it
// learns of a new one from the same broadcast.
func TestListenerFindsAPurgeWhoseBroadcastWasLost(t *testing.T) {
	redis := newRedisStore(newFakeRedis())
	for _, tc := range []struct {
		name  string
		store Store
		gate  *PurgeGate
	}{
		{"memory", NewMemoryStore(1 << 20), nil},
		{"redis", redis, redis.PurgeGate()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			settings := &countingReloader{}
			listener := &NotifyListener{
				Pool: pool, Store: tc.store, PurgeGate: tc.gate, Settings: settings, CheckInterval: 20 * time.Millisecond,
				Channel: "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
			}
			startListener(t, pool, listener)
			set := func(key string, tags ...string) {
				t.Helper()
				generation, err := deploy.LatestPurgeGeneration(ctx, pool)
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now()
				if err := tc.store.Set(ctx, key, Entry{Body: []byte("old"), Tags: tags, Generation: generation, StoredAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
			purged := func(key string) bool {
				entry, ok, err := tc.store.Get(ctx, key)
				return err == nil && ok && entry.Purged
			}
			waitFor(t, "a new page is not served", func() bool {
				set("/one/", "entry:one", "site")
				return !purged("/one/")
			})
			set("/two/", "entry:two", "site")
			set("/api/public/v1/languages", publicAPITag)

			before := settings.count()
			if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				return deploy.RecordTagsTx(ctx, tx, []string{"entry:one"})
			}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the recorded purge did not reach the store", func() bool { return purged("/one/") })
			waitFor(t, "the public API's copy was not purged", func() bool { return purged("/api/public/v1/languages") })
			if purged("/two/") {
				t.Error("a page without the tag was purged")
			}
			if settings.count() == before {
				t.Error("the settings were not reloaded before the purge")
			}

			// A purge that was applied is not applied again.
			set("/one/", "entry:one", "site")
			reloads := settings.count()
			time.Sleep(200 * time.Millisecond)
			if purged("/one/") || settings.count() != reloads {
				t.Errorf("a later check purged again: page purged %v, settings reloads %d, want %d", purged("/one/"), settings.count(), reloads)
			}
		})
	}
}

// Rows beyond PurgeGenerationsKept are pruned, so a listener that comes back
// after more publishes than that cannot tell which pages changed.
func TestListenerPurgesEverythingWhenRecordedPurgesWerePruned(t *testing.T) {
	pool := testdb.Open(t)
	tags := make([]string, deploy.PurgeGenerationsKept)
	for i := range tags {
		tags[i] = fmt.Sprintf("entry:%d", i)
	}
	recordPurgedTags(t, pool, tags...)
	listener := &NotifyListener{Pool: pool}
	if missed, err := listener.missedPurges(t.Context()); err != nil || !slices.Contains(missed.Tags, "site") {
		t.Fatalf("first check = %d tags, site %v, error %v; want site", len(missed.Tags), slices.Contains(missed.Tags, "site"), err)
	}
	recordPurgedTags(t, pool, "entry:1")
	if missed, err := listener.missedPurges(t.Context()); err != nil || slices.Contains(missed.Tags, "site") || !slices.Contains(missed.Tags, "entry:1") {
		t.Fatalf("next check = %q, error %v; want entry:1 without site", missed.Tags, err)
	}
	if missed, err := listener.missedPurges(t.Context()); err != nil || len(missed.Tags) != 0 {
		t.Fatalf("check without a new purge = %q, error %v; want none", missed.Tags, err)
	}
}
