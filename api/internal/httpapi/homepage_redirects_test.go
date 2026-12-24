package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

// chooseHomepage saves the site settings with entry as the homepage of lang and
// returns the redirects the answer says win over it.
func chooseHomepage(t *testing.T, app *fiber.App, token, lang string, entry uuid.UUID) []redirects.HomeRedirect {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token,
		map[string]any{"languages": map[string]any{lang: map[string]any{"home_entry_id": entry}}})
	if status != http.StatusOK {
		t.Fatalf("save settings: %d %s", status, raw)
	}
	var saved struct {
		HomeRedirects []redirects.HomeRedirect `json:"home_redirects"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	return saved.HomeRedirects
}

func setStatus(t *testing.T, app *fiber.App, token string, id uuid.UUID, body map[string]any) {
	t.Helper()
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token, body); status != http.StatusOK {
		t.Fatalf("set status %v: %d %s", body["status"], status, raw)
	}
}

func draftPageIn(t *testing.T, app *fiber.App, token, lang, slug string) uuid.UUID {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "page", "slug": slug, "lang": lang, "title": slug})
	if status != http.StatusCreated {
		t.Fatalf("create %s page %s: %d %s", lang, slug, status, raw)
	}
	return decodeData[content.Entry](t, raw).ID
}

func workScheduler(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := scheduler.NewWorker(pool, &testdb.Notifier{}).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatal(err)
	}
}

func TestChosenHomepageRemovesTheRedirectAtItsRoot(t *testing.T) {
	for _, lang := range []struct{ code, root, mirror string }{{"en", "/", "/index.md"}, {"de", "/de/", "/de.md"}} {
		for _, tc := range []struct {
			name string
			// goLive runs after the settings chose the page, for a page that was not live yet.
			goLive func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token string, id uuid.UUID)
		}{
			{"a published page", nil},
			{"a page published later", func(t *testing.T, app *fiber.App, _ *pgxpool.Pool, token string, id uuid.UUID) {
				setStatus(t, app, token, id, map[string]any{"status": "published"})
			}},
			{"a page the scheduler publishes", func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token string, id uuid.UUID) {
				setStatus(t, app, token, id, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)})
				if _, err := pool.Exec(t.Context(), `UPDATE entries SET publish_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
					t.Fatal(err)
				}
				workScheduler(t, pool)
			}},
		} {
			t.Run(lang.code+"/"+tc.name, func(t *testing.T) {
				app, pool := germanSwitchedOff(t)
				if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = true WHERE code = 'de'`); err != nil {
					t.Fatal(err)
				}
				admin := tokenFor(t, pool, "administrator")
				home := publishedPageIn(t, app, admin, lang.code, "home")
				if status, raw := putLive(t, app, pool, home, admin,
					map[string]any{"type": "page", "slug": "welcome", "lang": lang.code, "title": "Welcome"}); status != http.StatusOK {
					t.Fatalf("rename: %d %s", status, raw)
				}
				// A change of a language's URL prefix moves the Markdown copy as well.
				if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status, entry_id)
					VALUES ($1, $2, '/welcome.md', 301, $3)`, uuid.New(), lang.mirror, home); err != nil {
					t.Fatal(err)
				}

				start := draftPageIn(t, app, admin, lang.code, "start")
				if tc.goLive == nil {
					setStatus(t, app, admin, start, map[string]any{"status": "published"})
				}
				if hidden := chooseHomepage(t, app, admin, lang.code, start); len(hidden) > 0 {
					t.Errorf("home_redirects = %v, want none: the redirect goes away by itself", hidden)
				}
				if tc.goLive != nil {
					if status, _, _ := visit(t, pool, lang.root); status != http.StatusMovedPermanently {
						t.Errorf("%s answers %d while the homepage is a draft, want the redirect", lang.root, status)
					}
					tc.goLive(t, app, pool, admin, start)
				}

				for _, path := range []string{lang.root, lang.mirror} {
					if status, location, _ := visit(t, pool, path); status != http.StatusOK {
						t.Errorf("%s answers %d to %q, want the chosen homepage", path, status, location)
					}
				}
			})
		}
	}
}

// An upgraded site can have such a redirect while its homepage is live.
func TestPublishingALiveHomepageAgainRemovesTheRedirectAtItsRoot(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	start := publishedPageIn(t, app, admin, "en", "start")
	chooseHomepage(t, app, admin, "en", start)
	if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status, entry_id)
		VALUES ($1, '/', '/welcome/', 301, $2)`, uuid.New(), start); err != nil {
		t.Fatal(err)
	}
	if status, raw := putLive(t, app, pool, start, admin,
		map[string]any{"type": "page", "slug": "start", "lang": "en", "title": "A new title"}); status != http.StatusOK {
		t.Fatalf("publish the change: %d %s", status, raw)
	}
	if status, location, _ := visit(t, pool, "/"); status != http.StatusOK {
		t.Errorf("/ answers %d to %q, want the chosen homepage", status, location)
	}
}

func TestHomeRedirectsNeedRedirectsManage(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", admin,
		map[string]any{"source_path": "/", "target": "https://example.org/", "status": 302}); status != http.StatusCreated {
		t.Fatalf("create redirect: %d %s", status, raw)
	}
	start := publishedPageIn(t, app, admin, "en", "start")
	settingsOnly, _ := scopedToken(t, pool, auth.RoleAdministrator, auth.CapSettingsManage)
	if got := chooseHomepage(t, app, settingsOnly, "en", start); len(got) > 0 {
		t.Errorf("home_redirects for a token without redirects:manage = %v, want none", got)
	}
}

func TestChosenHomepageKeepsManagedRedirects(t *testing.T) {
	create := func(t *testing.T, app *fiber.App, token, source string) {
		t.Helper()
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", token,
			map[string]any{"source_path": source, "target": "https://example.org/", "status": 302}); status != http.StatusCreated {
			t.Fatalf("create redirect: %d %s", status, raw)
		}
	}
	for _, tc := range []struct {
		name, source string
		manage       func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token string)
	}{
		{"made by a person", "/", func(t *testing.T, app *fiber.App, _ *pgxpool.Pool, token string) { create(t, app, token, "/") }},
		{"a pattern", "/*", func(t *testing.T, app *fiber.App, _ *pgxpool.Pool, token string) { create(t, app, token, "/*") }},
		{"edited by a person", "/", func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token string) {
			home := publishedPageIn(t, app, token, "en", "home")
			if status, raw := putLive(t, app, pool, home, token,
				map[string]any{"type": "page", "slug": "welcome", "lang": "en", "title": "Welcome"}); status != http.StatusOK {
				t.Fatalf("rename: %d %s", status, raw)
			}
			var id uuid.UUID
			if err := pool.QueryRow(t.Context(), `SELECT id FROM redirects WHERE source_path = '/'`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/redirects/"+id.String(), token,
				map[string]any{"source_path": "/", "target": "https://example.org/", "status": 302}); status != http.StatusOK {
				t.Fatalf("edit redirect: %d %s", status, raw)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testdb.Open(t)
			app, pool := testApp(t)
			admin := tokenFor(t, pool, "administrator")
			tc.manage(t, app, pool, admin)
			start := draftPageIn(t, app, admin, "en", "start")
			// The administrator hears of it on the save, before the page is live.
			want := []redirects.HomeRedirect{{Lang: "en", SourcePath: tc.source}}
			if got := chooseHomepage(t, app, admin, "en", start); !slices.Equal(got, want) {
				t.Errorf("home_redirects = %v, want %v", got, want)
			}
			setStatus(t, app, admin, start, map[string]any{"status": "published"})
			if status, location, _ := visit(t, pool, "/"); status != http.StatusFound || location != "https://example.org/" {
				t.Errorf("/ answers %d to %q, want the managed redirect", status, location)
			}
		})
	}
}

// Neither write would see the other's change if they did not wait for each
// other, and the redirect would stay.
func TestChoosingAHomepageWaitsForItsPublication(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	home := publishedPageIn(t, app, admin, "en", "home")
	if status, raw := putLive(t, app, pool, home, admin,
		map[string]any{"type": "page", "slug": "welcome", "lang": "en", "title": "Welcome"}); status != http.StatusOK {
		t.Fatalf("rename: %d %s", status, raw)
	}
	start := draftPageIn(t, app, admin, "en", "start")

	publish, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = publish.Rollback(context.Background()) })
	if err := redirects.LockAddressesTx(t.Context(), publish); err != nil {
		t.Fatal(err)
	}
	if _, err := publish.Exec(t.Context(), `UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`, start); err != nil {
		t.Fatal(err)
	}
	saved := make(chan error, 1)
	go func() {
		_, err := settings.NewStore(pool, &testdb.Notifier{}).Put(t.Context(), uuid.Nil,
			settings.Input{Languages: map[string]settings.LanguageSettings{"en": {HomeEntryID: &start}}})
		saved <- err
	}()
	testdb.WaitForLanguageLock(t, pool, saved)
	if err := publish.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if status, location, _ := visit(t, pool, "/"); status != http.StatusOK {
		t.Errorf("/ answers %d to %q, want the chosen homepage", status, location)
	}
}

// movedOffTheRoot publishes a page with the slug home, renames it twice and
// returns its id. The moves leave automatic redirects at /, at its Markdown copy
// and at /welcome/.
func movedOffTheRoot(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token string) uuid.UUID {
	t.Helper()
	id := publishedPageIn(t, app, token, "en", "home")
	for _, slug := range []string{"welcome", "about"} {
		if status, raw := putLive(t, app, pool, id, token,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Welcome"}); status != http.StatusOK {
			t.Fatalf("rename to %s: %d %s", slug, status, raw)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status, entry_id)
		VALUES ($1, '/index.md', '/about.md', 301, $2)`, uuid.New(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Without its entry an automatic redirect counts as made by a person, so
// choosing a homepage would warn about it instead of removing it.
func TestDeletingAnEntryRemovesItsRedirectsAtTheRoot(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	id := movedOffTheRoot(t, app, pool, admin)
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", admin,
		map[string]any{"source_path": "/managed/", "target": "/about/", "status": 301}); status != http.StatusCreated {
		t.Fatalf("create redirect: %d %s", status, raw)
	}

	// The trash is not a delete: the entry can come back with all it had.
	for _, status := range []string{"trash", "draft", "trash"} {
		setStatus(t, app, admin, id, map[string]any{"status": status})
		var kept int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM redirects WHERE entry_id = $1
			AND source_path IN ('/', '/index.md', '/welcome/')`, id).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept != 3 {
			t.Errorf("the entry has %d of its 3 redirects with the status %s", kept, status)
		}
	}

	if status, raw := apiRequest(t, app, http.MethodDelete, "/api/v1/admin/entries/"+id.String(), admin, nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, raw)
	}
	for _, path := range []string{"/", "/index.md"} {
		if target, _, found := redirectAt(t, pool, path); found {
			t.Errorf("%s still redirects to %s, the address of the deleted entry", path, target)
		}
	}
	for _, path := range []string{"/welcome/", "/managed/"} {
		if target, _, _ := redirectAt(t, pool, path); target != "/about/" {
			t.Errorf("redirect at %s = %q, want /about/", path, target)
		}
	}
	if hidden := chooseHomepage(t, app, admin, "en", publishedPageIn(t, app, admin, "en", "start")); len(hidden) > 0 {
		t.Errorf("home_redirects = %v, want none", hidden)
	}
}

// Publishing must not wait for a redirect import, which locks the table until
// it ends, when there is no redirect at the root to remove.
func TestPublishingWithAHomepageDoesNotWaitForRedirectWrites(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	start := publishedPageIn(t, app, admin, "en", "start")
	chooseHomepage(t, app, admin, "en", start)

	redirectWrite, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = redirectWrite.Rollback(context.Background()) })
	if _, err := redirectWrite.Exec(t.Context(), `LOCK TABLE redirects IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	store := content.NewStore(pool, &testdb.Notifier{})
	e, err := store.Update(ctx, start, content.Input{Type: "page", Slug: "start", Lang: "en", Title: "A new title"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishDraft(ctx, start, e.Version, nil); err != nil {
		t.Errorf("publish while a redirect write holds the table: %v", err)
	}
}

func TestSettingsSaveGivesUpOnALongEntryWrite(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	admin := tokenFor(t, pool, "administrator")
	save := func() (int, []byte) {
		t.Helper()
		return apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin,
			map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": "Renamed"}}})
	}
	entryWrite, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = entryWrite.Rollback(context.Background()) })
	if err := redirects.LockAddressesTx(t.Context(), entryWrite); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	status, raw := save()
	if waited := time.Since(started); waited > 5*time.Second {
		t.Errorf("the save waited %s for the entry write", waited)
	}
	var problem struct{ Code, Detail string }
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatal(err)
	}
	if status != http.StatusConflict || problem.Code != "busy" || !strings.Contains(problem.Detail, "try again") {
		t.Errorf("save during an entry write = %d %s, want 409 busy with a text that says to try again", status, raw)
	}
	if err := entryWrite.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status, raw := save(); status != http.StatusOK {
		t.Errorf("save after the entry write = %d %s, want 200", status, raw)
	}
}
