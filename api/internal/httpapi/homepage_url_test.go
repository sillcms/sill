package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

func addGerman(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de')
		ON CONFLICT (code) DO UPDATE SET url_prefix = 'de', active = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
}

func saveHomes(t *testing.T, store *settings.Store, homes map[string]uuid.UUID) {
	t.Helper()
	in := settings.Input{Languages: map[string]settings.LanguageSettings{}}
	for lang, id := range homes {
		in.Languages[lang] = settings.LanguageSettings{HomeEntryID: &id}
	}
	if _, err := store.Put(t.Context(), uuid.Nil, in); err != nil {
		t.Fatalf("save homepages: %v", err)
	}
}

type entryURLs struct {
	Slug         string `json:"slug"`
	URL          string `json:"url"`
	Translations []struct {
		Slug string `json:"slug"`
		URL  string `json:"url"`
	} `json:"translations"`
}

// homepageDoor is a front door with a page cache over the API, wired to the
// purge listener as the server wires them.
type homepageDoor struct {
	door    *fiber.App
	store   *settings.Store
	publish func()
	// apiReads counts the requests the cache did not answer.
	apiReads *atomic.Int64
}

func newHomepageDoor(t *testing.T, pool *pgxpool.Pool) homepageDoor {
	t.Helper()
	notify := &testdb.Notifier{}
	store := settings.NewStore(pool, notify)
	cache, err := settings.NewCache(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.SiteURL = "https://example.test"
		d.SiteSettings = cache
		d.SettingsCache = cache
	})
	reads := &atomic.Int64{}
	serve := adaptor.FiberApp(app)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		serve(w, r)
	}))
	t.Cleanup(api.Close)
	pages := sitecache.NewMemoryStore(1 << 20)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: api.URL, Cache: pages, Timeout: 5 * time.Second, PublicAPIRate: 10_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	channel := "homepage_url_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	listener := &sitecache.NotifyListener{Pool: pool, Store: pages, Channel: channel, Settings: cache}
	go func() { _ = listener.Run(ctx) }()
	return homepageDoor{door: door, store: store, apiReads: reads, publish: func() {
		t.Helper()
		publisher := sitecache.CachePublisher{Pool: pool, Channel: channel}
		if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: notify.Tags()}); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}}
}

// get reads a list or one entry through the front door, keyed by slug.
func (h homepageDoor) get(t *testing.T, path string) map[string]entryURLs {
	t.Helper()
	resp, err := h.door.Test(httptest.NewRequest(http.MethodGet, "/api/public/v1/"+path, nil), fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		t.Fatalf("%s = %d %s", path, resp.StatusCode, raw)
	}
	var list []entryURLs
	if json.Unmarshal(body.Data, &list) != nil {
		list = make([]entryURLs, 1)
		if err := json.Unmarshal(body.Data, &list[0]); err != nil {
			t.Fatalf("%s: %v in %s", path, err, raw)
		}
	}
	out := map[string]entryURLs{}
	for _, e := range list {
		out[e.Slug] = e
	}
	return out
}

// waitFor publishes the saved settings until the entry at path has the URL
// want, since the listener may not be listening yet at the first publish.
func (h homepageDoor) waitFor(t *testing.T, path, slug, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.publish()
		got := h.get(t, path)[slug].URL
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("url of %s in %s = %q, want %q", slug, path, got, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPublicAPIGivesAHomepageTheLanguageRoot(t *testing.T) {
	pool := testdb.Open(t)
	addGerman(t, pool)
	company := seoEntry(t, pool, "page", "company", "published", `{}`, `[]`)
	hello := seoEntry(t, pool, "post", "hello", "published", `{}`, `[]`)
	ueber := seoEntryIn(t, pool, "de", "page", "ueber-uns", nil, "published", `{}`, `[]`)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET translation_group = $1 WHERE id = $2`, company, ueber); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `WITH term AS (
			INSERT INTO terms (id, taxonomy, slug, name, lang, translation_group)
			VALUES (gen_random_uuid(), 'category', 'news', 'News', 'en', gen_random_uuid()) RETURNING id)
		INSERT INTO entry_terms (entry_id, term_id) SELECT $1, id FROM term`, hello); err != nil {
		t.Fatal(err)
	}
	h := newHomepageDoor(t, pool)

	const site = "https://example.test"
	check := func(t *testing.T, want map[string]string) {
		t.Helper()
		for _, path := range []string{
			"entries/page/en/company", "entries/page/de/ueber-uns", "entries/post/en/hello",
			"entries?lang=en", "entries?lang=de", "terms/category/en/news/entries",
			"search?lang=en&q=company", "search?lang=en&q=hello",
		} {
			got := h.get(t, path)
			if len(got) == 0 {
				t.Errorf("%s has no entries", path)
			}
			for slug, e := range got {
				if e.URL != site+want[slug] {
					t.Errorf("%s: url of %s = %q, want %q", path, slug, e.URL, site+want[slug])
				}
				for _, tr := range e.Translations {
					if tr.URL != site+want[tr.Slug] {
						t.Errorf("%s: url of translation %s = %q, want %q", path, tr.Slug, tr.URL, site+want[tr.Slug])
					}
				}
			}
		}
	}

	check(t, map[string]string{"company": "/company/", "ueber-uns": "/de/ueber-uns/", "hello": "/blog/hello/"})
	before := h.apiReads.Load()
	check(t, map[string]string{"company": "/company/", "ueber-uns": "/de/ueber-uns/", "hello": "/blog/hello/"})
	if n := h.apiReads.Load() - before; n != 0 {
		t.Fatalf("%d answers were not cached, so this test would not notice a stale one", n)
	}

	t.Run("a page", func(t *testing.T) {
		saveHomes(t, h.store, map[string]uuid.UUID{"en": company, "de": ueber})
		h.waitFor(t, "entries/page/en/company", "company", site+"/")
		check(t, map[string]string{"company": "/", "ueber-uns": "/de/", "hello": "/blog/hello/"})
	})
	t.Run("then a post", func(t *testing.T) {
		saveHomes(t, h.store, map[string]uuid.UUID{"en": hello})
		h.waitFor(t, "entries/post/en/hello", "hello", site+"/")
		check(t, map[string]string{"company": "/company/", "ueber-uns": "/de/ueber-uns/", "hello": "/"})
	})
}

func TestAgentPreviewFetchesAHomepageAtTheLanguageRoot(t *testing.T) {
	app, pool, _ := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("# " + r.URL.Path)) })
	addGerman(t, pool)
	page := seoEntry(t, pool, "page", "about", "published", `{}`, `[]`)
	post := seoEntryIn(t, pool, "de", "post", "hallo", nil, "published", `{}`, `[]`)
	other := seoEntry(t, pool, "page", "contact", "published", `{}`, `[]`)
	saveHomes(t, settings.NewStore(pool, &testdb.Notifier{}), map[string]uuid.UUID{"en": page, "de": post})
	for _, tt := range []struct {
		name, kind string
		entry      uuid.UUID
		want       string
	}{
		{"page markdown", "markdown", page, "/index.md"},
		{"page JSON-LD", "jsonld", page, "/"},
		{"post markdown", "markdown", post, "/de.md"},
		{"post JSON-LD", "jsonld", post, "/de/"},
		{"any other page", "markdown", other, "/contact.md"},
	} {
		if got := getPreview(t, app, "kind="+tt.kind+"&entry="+tt.entry.String()).Data; got.Path != tt.want || got.Status != http.StatusOK {
			t.Errorf("%s = %s with status %d, want %s", tt.name, got.Path, got.Status, tt.want)
		}
	}
}
