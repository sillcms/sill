package sitecache

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/languages"
	"gocms/api/internal/testdb"
)

// sitemapOrigin draws the language sitemap from the database as it is now, with
// the tags languageSitemapCacheTags in web/src/lib/sitemap.ts gives it.
func sitemapOrigin(t *testing.T, entries *content.Store, renders *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		lang := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/sitemap-"), ".xml")
		langs, err := entries.Languages(r.Context())
		if err != nil {
			t.Error(err)
		}
		tags, active := []string{"site"}, false
		for _, l := range langs {
			active = active || l.Code == lang
			tags = append(tags, "lang:"+l.Code, "list:post:"+l.Code, "list:page:"+l.Code)
		}
		if !active {
			http.NotFound(w, r)
			return
		}
		list, _, err := entries.ListPublishedKeyset(r.Context(), lang, "", 100, 0, nil, content.Fallback{})
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("X-Cache-Tags", strings.Join(tags, ", "))
		for _, e := range list {
			_, _ = fmt.Fprintf(w, "<loc>%s</loc>", e.Slug)
		}
		_, _ = io.WriteString(w, "<!-- "+lang+" -->")
	})
}

func TestEveryChangeOfTheSitemapRefreshesTheStoredCopy(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	notifier := &testdb.Notifier{}
	entries := content.NewStore(pool, notifier)
	langs := languages.NewStore(pool, notifier)
	// Tests of other packages leave the language in the shared test database.
	testdb.RemoveLanguages(t, pool, "de")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	if _, err := langs.Create(ctx, languages.Input{Code: "de", Name: "Deutsch"}); err != nil {
		t.Fatal(err)
	}
	cache := NewMemoryStore(1 << 20)
	var renders atomic.Int64
	app, _ := newTestDoor(t, sitemapOrigin(t, entries, &renders), cache, nil)

	// sitemap purges what the change before it recorded, then reads the sitemap
	// three times and expects one render at most.
	sitemap := func(step, lang string, wantStatus int) string {
		t.Helper()
		if err := cache.PurgeTags(ctx, EventTags(deploy.PublishEvent{Tags: notifier.Tags()})); err != nil {
			t.Fatal(err)
		}
		notifier.Reset()
		renders.Store(0)
		var body []byte
		for range 3 {
			var status int
			if status, _, body = request(t, app, http.MethodGet, "/sitemap-"+lang+".xml", nil); status != wantStatus {
				t.Fatalf("%s: sitemap-%s.xml = %d, want %d", step, lang, status, wantStatus)
			}
		}
		if got := renders.Load(); wantStatus == http.StatusOK && got > 1 {
			t.Fatalf("%s: renders for three requests = %d, want 1 at most", step, got)
		}
		return string(body)
	}
	expect := func(step, body, want string, absent ...string) {
		t.Helper()
		if !strings.Contains(body, "<loc>"+want+"</loc>") {
			t.Errorf("%s: sitemap %q lacks %s", step, body, want)
		}
		for _, slug := range absent {
			if strings.Contains(body, "<loc>"+slug+"</loc>") {
				t.Errorf("%s: sitemap %q still lists %s", step, body, slug)
			}
		}
	}

	if body := sitemap("empty site", "de", http.StatusOK); strings.Contains(body, "<loc>") {
		t.Fatalf("empty site: sitemap %q", body)
	}
	in := content.Input{Type: "post", Lang: "de", Slug: "eins", Title: "Eins", Body: json.RawMessage(`[]`), SEO: json.RawMessage(`{}`)}
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	entry, err := entries.Create(ctx, in, editor)
	if err != nil {
		t.Fatal(err)
	}
	if body := sitemap("draft", "de", http.StatusOK); strings.Contains(body, "<loc>") {
		t.Fatalf("draft: sitemap %q", body)
	}
	if entry, err = entries.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	expect("publish", sitemap("publish", "de", http.StatusOK), "eins")

	in.Slug = "zwei"
	if entry, err = entries.Update(ctx, entry.ID, in, editor); err != nil {
		t.Fatal(err)
	}
	if entry, err = entries.PublishDraft(ctx, entry.ID, entry.Version, editor); err != nil {
		t.Fatal(err)
	}
	expect("slug change", sitemap("slug change", "de", http.StatusOK), "zwei", "eins")

	off, on := false, true
	if _, err := langs.Update(ctx, "de", languages.Update{Active: &off}); err != nil {
		t.Fatal(err)
	}
	sitemap("language off", "de", http.StatusNotFound)
	if _, err := langs.Update(ctx, "de", languages.Update{Active: &on}); err != nil {
		t.Fatal(err)
	}
	expect("language on", sitemap("language on", "de", http.StatusOK), "zwei")

	if _, err := entries.SetStatus(ctx, entry.ID, "draft"); err != nil {
		t.Fatal(err)
	}
	if body := sitemap("unpublish", "de", http.StatusOK); strings.Contains(body, "<loc>") {
		t.Fatalf("unpublish: sitemap %q still lists the entry", body)
	}
}
