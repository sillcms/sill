package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// purgedTags publishes entry:1 through the last publisher and returns the tags
// the CDN endpoint received.
func purgedTags(t *testing.T, publishers []string, staticActive deploy.ModeReader) []string {
	t.Helper()
	return purgedTagsFor(t, publishers, staticActive, deploy.PublishEvent{Tags: []string{"entry:1"}})
}

func purgedTagsFor(t *testing.T, publishers []string, staticActive deploy.ModeReader, event deploy.PublishEvent) []string {
	t.Helper()
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		got = append(got, body["tags"]...)
	}))
	defer server.Close()
	list := newPublishers(config.Config{
		PageCache: "memory", Publishers: publishers,
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "tags", CDNTagHeader: "Cache-Tag",
	}, nil, staticActive, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), event); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	slices.Sort(got)
	return got
}

func TestCDNPublisherPurgesPublicAPIWithChangedTags(t *testing.T) {
	got := purgedTags(t, []string{"cache", "cdn"}, nil)
	if !slices.Equal(got, []string{"entry:1", "every-publish", "public-api"}) {
		t.Fatalf("purged tags = %v, want [entry:1 every-publish public-api]", got)
	}
}

// An address purge changed nothing, so the CDN drops only that address and
// the fallback-tagged pages its own tags no longer identify: not the public
// API or, in static mode, the whole site.
func TestCDNPublisherPurgesPathTagsAndFallbackForAddressPurge(t *testing.T) {
	path := deploy.PathTag("/about")
	want := []string{"every-publish", path}
	staticMode := func(context.Context, deploy.RowQuerier) (bool, error) { return true, nil }
	event := deploy.PublishEvent{AddressPurge: true, Tags: []string{path}}
	if got := purgedTagsFor(t, []string{"cache", "cdn"}, nil, event); !slices.Equal(got, want) {
		t.Fatalf("live: purged tags = %v, want %v", got, want)
	}
	if got := purgedTagsFor(t, []string{"cdn", "static"}, staticMode, event); !slices.Equal(got, want) {
		t.Fatalf("static: purged tags = %v, want %v", got, want)
	}
}

func TestCDNPublisherRunsAfterStaticAndPurgesSiteInStaticMode(t *testing.T) {
	list := newPublishers(config.Config{Publishers: []string{"cdn", "static"}, CDNPurgeURL: "https://cdn.example/purge"}, nil, nil, nil, nil)
	if _, ok := list[1].(*deploy.StaticPublisher); !ok || len(list) != 3 {
		t.Fatalf("publishers = %T, want cache, static, then cdn last", list)
	}
	cases := []struct {
		name   string
		active deploy.ModeReader
		want   []string
	}{
		{"static", func(context.Context, deploy.RowQuerier) (bool, error) { return true, nil }, []string{"entry:1", "every-publish", "public-api", "site"}},
		{"live", func(context.Context, deploy.RowQuerier) (bool, error) { return false, nil }, []string{"entry:1", "every-publish", "public-api"}},
		{"unreadable mode", func(context.Context, deploy.RowQuerier) (bool, error) { return false, errors.New("db down") }, []string{"entry:1", "every-publish", "public-api", "site"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := purgedTags(t, []string{"cdn", "static"}, tc.active); !slices.Equal(got, tc.want) {
				t.Fatalf("purged tags = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCDNTagHeaderOnlyWithCDNPublisher(t *testing.T) {
	cfg := config.Config{Publishers: []string{"cache", "cdn"}, CDNTagHeader: "Cache-Tag"}
	if got := cdnTagHeader(cfg); got != "Cache-Tag" {
		t.Fatalf("cdnTagHeader = %q, want Cache-Tag", got)
	}
	cfg.Publishers = []string{"cache"}
	if got := cdnTagHeader(cfg); got != "" {
		t.Fatalf("cdnTagHeader without the cdn publisher = %q, want empty", got)
	}
	cfg.Publishers, cfg.CDNPurgeMode = []string{"cache", "cdn"}, "urls"
	if got := cdnTagHeader(cfg); got != "" {
		t.Fatalf("cdnTagHeader in URL mode = %q, want empty", got)
	}
}

func TestCDNPublisherPurgesEntryURLsInURLMode(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'post', 'hello', 'en', $1, 'published', 'Hello', now())`, id); err != nil {
		t.Fatal(err)
	}
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		got = append(got, body["files"]...)
	}))
	defer server.Close()
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, SiteURL: "https://www.example.com",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
		CDNPurgeMode: "urls", CDNPurgeBatch: 30, CDNPurgeMaxURLs: 100,
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:" + id.String()}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	slices.Sort(got)
	if want := []string{"https://www.example.com/blog/hello.md", "https://www.example.com/blog/hello/"}; !slices.Equal(got, want) {
		t.Fatalf("purged URLs = %v, want %v", got, want)
	}
}

func TestCDNPublisherKeepsTaggedEntryWhenCapped(t *testing.T) {
	pool := testdb.Open(t)
	insert := func(slug string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, 'post', $2, 'en', $1, 'published', $2, now())`, id, slug); err != nil {
			t.Fatal(err)
		}
		return id
	}
	news := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, 'category', 'en', 'news', 'News', $1)`, news); err != nil {
		t.Fatal(err)
	}
	tag := func(entry uuid.UUID) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry, news); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 30 {
		tag(insert(fmt.Sprintf("a-%d", i)))
	}
	last := insert("zebra-facts")
	tag(last)
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		got = append(got, body["files"]...)
	}))
	defer server.Close()
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, SiteURL: "https://www.example.com",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
		CDNPurgeMode: "urls", CDNPurgeBatch: 30, CDNPurgeMaxURLs: 10,
	}, pool, nil, nil, nil)
	tags := []string{"entry:" + last.String(), "term:" + news.String(), "list:post:en", "lang:en"}
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("purged %d URLs, want the cap of 10: %v", len(got), got)
	}
	for _, want := range []string{"https://www.example.com/blog/zebra-facts/", "https://www.example.com/blog/zebra-facts.md"} {
		if !slices.Contains(got, want) {
			t.Errorf("capped purge %v is missing %s", got, want)
		}
	}
}

func TestCDNPublisherSkipsPurgeWhenTurnedOff(t *testing.T) {
	pool := testdb.Open(t)
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer server.Close()
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, CDNPurgeURL: logging.Secret(server.URL),
		CDNPurgeMethod: http.MethodPost, CDNPurgeField: "tags",
	}, pool, nil, nil, nil)
	publish := func() {
		t.Helper()
		if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1"}}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}
	publish()
	if hits != 1 {
		t.Fatalf("purges with the flag unset = %d, want 1", hits)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, cdn_purge_enabled) VALUES (true, false)
		ON CONFLICT (id) DO UPDATE SET cdn_purge_enabled = false`); err != nil {
		t.Fatal(err)
	}
	publish()
	if hits != 1 {
		t.Fatalf("purges with purging off = %d, want still 1", hits)
	}
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1", "media:2"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if hits != 2 {
		t.Fatalf("purges of a changed image with purging off = %d, want 2", hits)
	}
}

func TestCDNConnectionTestSendsOneUnusedItem(t *testing.T) {
	var got map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
	}))
	defer server.Close()
	if cdnConnectionTest(config.Config{Publishers: []string{"cache"}}) != nil {
		t.Fatal("connection test without the cdn publisher, want nil")
	}
	test := cdnConnectionTest(config.Config{
		Publishers: []string{"cdn"}, SiteURL: "https://www.example.com/", CDNPurgeMode: "urls",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
	})
	if err := test(t.Context()); err != nil {
		t.Fatalf("connection test: %v", err)
	}
	if want := []string{"https://www.example.com/sill-connection-test/"}; !slices.Equal(got["files"], want) {
		t.Fatalf("test body = %v, want files %v", got, want)
	}
}

// deletedMediaTags deletes a stored image through the media store and returns
// the tags its deletion left for the next publish.
func deletedMediaTags(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, key string) []string {
	t.Helper()
	return deletedMediaTagsWithHash(t, pool, id, key, "x")
}

func deletedMediaTagsWithHash(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, key, sha string) []string {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(t.Context(), key, strings.NewReader("png"), 3, "image/png"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,status) VALUES ($1,$2,'a.png','image/png',3,'',$3,'live')`, id, key, sha); err != nil {
		t.Fatal(err)
	}
	notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
	store := media.NewStore(pool, driver, notifier, testdb.Jobs(t, pool))
	if _, err := store.Delete(t.Context(), id, &auth.User{Role: auth.RoleAdministrator}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	purge := media.NewPurgeWorker(pool, driver, notifier)
	for _, args := range testdb.QueuedArgs[media.PurgeDeletedArgs](t, pool, "purge_deleted_media") {
		if err := purge.Work(t.Context(), &river.Job[media.PurgeDeletedArgs]{Args: args}); err != nil {
			t.Fatalf("purge deleted media: %v", err)
		}
	}
	rows, err := pool.Query(t.Context(), `DELETE FROM pending_publish_tags RETURNING tag`)
	if err != nil {
		t.Fatal(err)
	}
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return tags
}

// purgeRecorder returns a CDN endpoint and the items its purges named under field.
func purgeRecorder(t *testing.T, field string) (*httptest.Server, *[]string) {
	t.Helper()
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		got = append(got, body[field]...)
	}))
	t.Cleanup(server.Close)
	return server, &got
}

func TestCDNPublisherPurgesDeletedImageURLsInURLMode(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	key := "2026/12/" + id.String() + ".png"
	tags := deletedMediaTags(t, pool, id, key)

	server, got := purgeRecorder(t, "files")
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, SiteURL: "https://www.example.com",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
		CDNPurgeMode: "urls", CDNPurgeBatch: 30, CDNPurgeMaxURLs: 100,
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	href := "%2Fmedia%2F2026%2F12%2F" + id.String() + ".png"
	want := []string{"https://www.example.com/media/" + key}
	for _, w := range []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"} {
		want = append(want, "https://www.example.com/_image/?href="+href+"&w="+w+"&q=85&f=webp")
	}
	for _, u := range want {
		if !slices.Contains(*got, u) {
			t.Errorf("purge of tags %v is missing %s; purged %v", tags, u, *got)
		}
	}
}

func TestCDNPublisherPurgesPublicMediaURLsInURLMode(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	key := "2026/12/" + id.String() + ".png"
	tags := deletedMediaTags(t, pool, id, key)

	server, got := purgeRecorder(t, "files")
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, SiteURL: "https://www.example.com",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
		CDNPurgeMode: "urls", CDNPurgeBatch: 30, CDNPurgeMaxURLs: 100,
		MediaDriver: "s3", MediaPublicURL: "https://www.example.com/files/", MediaS3Prefix: "site",
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	public := "https://www.example.com/files/site/" + key
	want := []string{public}
	for _, w := range []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"} {
		want = append(want, "https://www.example.com/_image/?href="+url.QueryEscape(public)+"&w="+w+"&q=85&f=webp")
	}
	for _, u := range want {
		if !slices.Contains(*got, u) {
			t.Errorf("purge of tags %v is missing %s; purged %v", tags, u, *got)
		}
	}
}

func TestCDNPublisherTagModeIgnoresMediaFileTags(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	tags := deletedMediaTags(t, pool, id, "2026/12/"+id.String()+".png")

	server, got := purgeRecorder(t, "tags")
	list := newPublishers(config.Config{
		Publishers:  []string{"cache", "cdn"},
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "tags",
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	slices.Sort(*got)
	if want := []string{"every-publish", "media:" + id.String(), "public-api"}; !slices.Equal(*got, want) {
		t.Fatalf("purged tags = %v, want %v", *got, want)
	}
}

func TestCDNPublisherPurgesDeletedImageAndFallbackTagWhenPurgingIsOff(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	tags := deletedMediaTags(t, pool, id, "2026/12/"+id.String()+".png")
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, cdn_purge_enabled) VALUES (true, false)
		ON CONFLICT (id) DO UPDATE SET cdn_purge_enabled = false`); err != nil {
		t.Fatal(err)
	}

	server, got := purgeRecorder(t, "tags")
	list := newPublishers(config.Config{
		Publishers:  []string{"cache", "cdn"},
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "tags",
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: append(tags, "entry:1")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	slices.Sort(*got)
	if want := []string{"every-publish", "media:" + id.String()}; !slices.Equal(*got, want) {
		t.Fatalf("purged tags = %v, want %v", *got, want)
	}
}

func TestCDNPublisherPurgesVersionedImageURLsWhenPurgingIsOff(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	key := "2026/12/" + id.String() + ".png"
	tags := deletedMediaTagsWithHash(t, pool, id, key, "0123abcd"+strings.Repeat("0", 56))
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, cdn_purge_enabled) VALUES (true, false)
		ON CONFLICT (id) DO UPDATE SET cdn_purge_enabled = false`); err != nil {
		t.Fatal(err)
	}

	server, got := purgeRecorder(t, "files")
	list := newPublishers(config.Config{
		Publishers: []string{"cache", "cdn"}, SiteURL: "https://www.example.com",
		CDNPurgeURL: logging.Secret(server.URL), CDNPurgeMethod: http.MethodPost, CDNPurgeField: "files",
		CDNPurgeMode: "urls", CDNPurgeBatch: 30, CDNPurgeMaxURLs: 100,
	}, pool, nil, nil, nil)
	if err := list[len(list)-1].Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	u := "https://www.example.com/_image/?href=%2Fmedia%2F2026%2F12%2F" + id.String() + ".png&w=640&q=85&f=webp&v=0123abcd"
	if !slices.Contains(*got, u) {
		t.Fatalf("purge of tags %v with purging off is missing %s; purged %v", tags, u, *got)
	}
}
