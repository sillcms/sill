package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

// germanSwitchedOff opens a clean database with English as the default
// language and German at /de/, switched off.
func germanSwitchedOff(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	testdb.Open(t)
	app, pool := testApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, name, url_prefix, active) VALUES ('de', 'Deutsch', 'de', false)
		ON CONFLICT (code) DO UPDATE SET url_prefix = 'de', active = false`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	return app, pool
}

// publishedPageIn creates and publishes a page as the user the token belongs to.
func publishedPageIn(t *testing.T, app *fiber.App, token, lang, slug string) uuid.UUID {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "page", "slug": slug, "lang": lang, "title": slug})
	if status != http.StatusCreated {
		t.Fatalf("create %s page %s: %d %s", lang, slug, status, raw)
	}
	id := decodeData[content.Entry](t, raw).ID
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token,
		map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish %s page %s: %d %s", lang, slug, status, raw)
	}
	return id
}

// visit asks a front door over pool's redirects for path. Its renderer answers
// every address with a page that names the address.
func visit(t *testing.T, pool *pgxpool.Pool, path string) (status int, location, body string) {
	t.Helper()
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "page at "+r.URL.Path)
	}))
	defer renderer.Close()
	table, err := sitecache.NewRedirectCache(t.Context(), redirects.NewStore(pool, &testdb.Notifier{}))
	if err != nil {
		t.Fatal(err)
	}
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: renderer.URL, Cache: sitecache.NewMemoryStore(1 << 20), Redirects: table, Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := door.Test(httptest.NewRequest(http.MethodGet, path, nil), fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Location"), string(raw)
}

func TestMoveInASwitchedOffLanguageLeavesOtherAddressesAlone(t *testing.T) {
	app, pool := germanSwitchedOff(t)
	author := tokenFor(t, pool, "author")
	for _, tc := range []struct{ slug, sitePath, oldPath, newPath string }{
		{"home", "/", "/de/", ""},
		{"about", "/about/", "/de/about/", "/de/about-moved/"},
	} {
		t.Run(tc.slug, func(t *testing.T) {
			id := publishedPageIn(t, app, author, "de", tc.slug)
			if status, raw := putLive(t, app, pool, id, author,
				map[string]any{"type": "page", "slug": tc.slug + "-moved", "lang": "de", "title": tc.slug}); status != http.StatusOK {
				t.Fatalf("move: %d %s", status, raw)
			}
			if status, location, body := visit(t, pool, tc.sitePath); status != http.StatusOK || body != "page at "+tc.sitePath {
				t.Errorf("%s answers %d %q to %q, want the site's own page", tc.sitePath, status, body, location)
			}
			if target, _, _ := redirectAt(t, pool, tc.oldPath); target != tc.newPath {
				t.Errorf("redirect at %s = %q, want %q", tc.oldPath, target, tc.newPath)
			}
		})
	}
}

// A caller with redirects:manage replaces the redirect at an entry's new
// address and points redirects to the old one at the new one, so an address
// without the language's prefix would change redirects of other pages.
func TestEditorMoveInASwitchedOffLanguageKeepsManagedRedirects(t *testing.T) {
	app, pool := germanSwitchedOff(t)
	editor := tokenFor(t, pool, "editor")
	managed := map[string]string{"/kontakt/": "/contact/", "/firma/": "/team/"}
	for source, target := range managed {
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", editor,
			map[string]any{"source_path": source, "target": target, "status": 301}); status != http.StatusCreated {
			t.Fatalf("create redirect %s: %d %s", source, status, raw)
		}
	}
	id := publishedPageIn(t, app, editor, "de", "team")
	if status, raw := putLive(t, app, pool, id, editor,
		map[string]any{"type": "page", "slug": "kontakt", "lang": "de", "title": "Kontakt"}); status != http.StatusOK {
		t.Fatalf("move: %d %s", status, raw)
	}
	for source, want := range managed {
		if target, _, _ := redirectAt(t, pool, source); target != want {
			t.Errorf("managed redirect at %s = %q, want %s", source, target, want)
		}
	}
}

func TestSwitchedOffLanguageKeepsItsPrefixReserved(t *testing.T) {
	app, pool := germanSwitchedOff(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, name, url_prefix) VALUES ('fr', 'Français', 'fr')
		ON CONFLICT (code) DO UPDATE SET url_prefix = 'fr', active = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "fr") })
	author := tokenFor(t, pool, "author")
	create := func(lang, slug string) (int, []byte) {
		t.Helper()
		return apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
			map[string]any{"type": "page", "slug": slug, "lang": lang, "title": slug})
	}
	if status, raw := create("en", "de"); status != http.StatusUnprocessableEntity {
		t.Errorf("English page with the slug de = %d %s, want 422", status, raw)
	}
	// Its address is /de/fr/, not the French home.
	if status, raw := create("de", "fr"); status != http.StatusCreated {
		t.Errorf("German page with the slug fr = %d %s, want 201", status, raw)
	}

	// A page can already have the address, because a language that is added
	// switched off may share it. It stays live and editable, and neither page
	// leaves a redirect there.
	id := publishedPageIn(t, app, author, "en", "german-visitors")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET slug = 'de' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	home := publishedPageIn(t, app, author, "de", "home")
	if status, raw := putLive(t, app, pool, home, author,
		map[string]any{"type": "page", "slug": "start", "lang": "de", "title": "Start"}); status != http.StatusOK {
		t.Fatalf("move the German home: %d %s", status, raw)
	}
	if status, location, _ := visit(t, pool, "/de/"); status != http.StatusOK {
		t.Errorf("/de/ answers %d to %q, want the English page", status, location)
	}
	for _, slug := range []string{"de", "for-germans"} {
		if status, raw := putLive(t, app, pool, id, author,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Edited"}); status != http.StatusOK {
			t.Fatalf("save the page at /de/ with the slug %s = %d %s, want 200", slug, status, raw)
		}
	}
	if target, _, found := redirectAt(t, pool, "/de/"); found {
		t.Errorf("the German home redirects to %q, want no redirect", target)
	}
}

// A working draft can have a slug that a language added later reserves, also
// while that language is switched off.
func TestWorkingDraftAtAReservedAddressIsRefused(t *testing.T) {
	app, pool := germanSwitchedOff(t)
	author := tokenFor(t, pool, "author")
	id := publishedPageIn(t, app, author, "en", "guests")
	usePrefix := func(prefix string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE languages SET url_prefix = $1 WHERE code = 'de'`, prefix); err != nil {
			t.Fatal(err)
		}
	}
	draft := map[string]any{"type": "page", "slug": "de", "lang": "en", "title": "German guests"}
	usePrefix("deutsch")
	status, raw := putEntry(t, app, pool, id, author, draft)
	if status != http.StatusOK {
		t.Fatalf("save the draft before German uses /de/: %d %s", status, raw)
	}
	schedule := func() (int, []byte) {
		t.Helper()
		return apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/draft/schedule", author,
			map[string]any{"publish_at": time.Now().Add(time.Hour)})
	}
	if status, raw = schedule(); status != http.StatusOK {
		t.Fatalf("schedule the draft: %d %s", status, raw)
	}
	version := decodeData[content.Entry](t, raw).Version
	usePrefix("de")

	if status, raw := putEntry(t, app, pool, id, author, draft); status != http.StatusUnprocessableEntity {
		t.Errorf("save the draft again = %d %s, want 422", status, raw)
	}
	if resp := draftRequest(t, app, http.MethodPost, id, "/draft/publish", author, version); resp.status != http.StatusUnprocessableEntity {
		t.Errorf("publish the draft = %d %s, want 422 like the save", resp.status, resp.body)
	}
	if status, raw := schedule(); status != http.StatusUnprocessableEntity {
		t.Errorf("schedule the draft again = %d %s, want 422 like the save", status, raw)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	workScheduler(t, pool)
	if status, location, _ := visit(t, pool, "/guests/"); status != http.StatusOK {
		t.Errorf("/guests/ answers %d to %q, want the live page", status, location)
	}
	var reason *string
	if err := pool.QueryRow(t.Context(), `SELECT needs_review_reason FROM entry_drafts WHERE entry_id = $1`, id).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason == nil || *reason != "slug would take over a content list or a language home page" {
		t.Errorf("reason on the scheduled draft = %v, want the one a save gives", reason)
	}
}

// scheduleNotes is what the entry list or detail says about a schedule that stopped.
type scheduleNotes struct {
	RevisionNote string `json:"revision_note"`
	Reason       string `json:"schedule_failure_reason"`
	UpdatedBy    struct {
		Name string `json:"name"`
	} `json:"updated_by"`
}

func TestStoppedScheduleKeepsTheEditorsNote(t *testing.T) {
	const reason = "slug would take over a content list or a language home page"
	app, pool := germanSwitchedOff(t)
	editor := tokenFor(t, pool, "editor")
	usePrefix := func(prefix string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE languages SET url_prefix = $1 WHERE code = 'de'`, prefix); err != nil {
			t.Fatal(err)
		}
	}
	due := func() uuid.UUID {
		t.Helper()
		usePrefix("deutsch")
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
			map[string]any{"type": "page", "slug": "de", "lang": "en", "title": "Prices", "revision_note": "New prices"})
		if status != http.StatusCreated {
			t.Fatalf("create = %d %s", status, raw)
		}
		id := decodeData[content.Entry](t, raw).ID
		setStatus(t, app, editor, id, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)})
		if _, err := pool.Exec(t.Context(), `UPDATE entries SET publish_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	want := func(when string, id uuid.UUID, note, reason string) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+id.String(), editor, nil)
		if status != http.StatusOK {
			t.Fatalf("detail = %d %s", status, raw)
		}
		detail := decodeData[scheduleNotes](t, raw)
		status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries", editor, nil)
		list := decodeData[[]scheduleNotes](t, raw)
		if status != http.StatusOK || len(list) != 1 {
			t.Fatalf("list = %d %s, want one entry", status, raw)
		}
		for where, got := range map[string]scheduleNotes{"detail": detail, "list": list[0]} {
			if got.RevisionNote != note || got.Reason != reason || got.UpdatedBy.Name == "" {
				t.Errorf("%s: %s = %+v, want note %q and reason %q", when, where, got, note, reason)
			}
		}
	}

	id := due()
	want("while it is scheduled", id, "New prices", "")
	usePrefix("de")
	workScheduler(t, pool)
	want("after the scheduler stopped it", id, "New prices", reason)
	if status, raw := putEntry(t, app, pool, id, editor,
		map[string]any{"type": "page", "slug": "prices", "lang": "en", "title": "Prices", "revision_note": "New address"}); status != http.StatusOK {
		t.Fatalf("save under a free address: %d %s", status, raw)
	}
	want("under a free address", id, "New address", "")
	if _, err := pool.Exec(t.Context(), `DELETE FROM entries WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}

	published := due()
	workScheduler(t, pool)
	setStatus(t, app, editor, published, map[string]any{"status": "draft"})
	usePrefix("de")
	want("an entry the scheduler did publish", published, "New prices", "")
}

func TestMoveIntoASwitchedOffLanguageLeavesNoRedirect(t *testing.T) {
	for _, role := range []string{"author", "editor"} {
		t.Run(role, func(t *testing.T) {
			app, pool := germanSwitchedOff(t)
			token := tokenFor(t, pool, role)
			if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", tokenFor(t, pool, "editor"),
				map[string]any{"source_path": "/us/", "target": "/about/", "status": 301}); status != http.StatusCreated {
				t.Fatalf("create redirect: %d %s", status, raw)
			}
			move := func(id uuid.UUID, lang, slug string) {
				t.Helper()
				if status, raw := putLive(t, app, pool, id, token,
					map[string]any{"type": "page", "slug": slug, "lang": lang, "title": slug}); status != http.StatusOK {
					t.Fatalf("move to %s %s: %d %s", lang, slug, status, raw)
				}
			}
			moved := publishedPageIn(t, app, token, "en", "company")
			move(moved, "en", "about")
			move(moved, "de", "about")
			if target, _, found := redirectAt(t, pool, "/about/"); found {
				t.Errorf("/about/ redirects to %q, which visitors can't open", target)
			}

			publishedPageIn(t, app, token, "en", "about")
			if status, location, _ := visit(t, pool, "/about/"); status != http.StatusOK {
				t.Errorf("/about/ answers %d to %q, want the new page there", status, location)
			}
			// Redirects that led to the old address stay, whoever made them.
			for _, source := range []string{"/company/", "/us/"} {
				if target, _, _ := redirectAt(t, pool, source); target != "/about/" {
					t.Errorf("redirect at %s = %q, want /about/", source, target)
				}
			}
		})
	}
}

// A draft can have the prefix of a language that was added switched off later.
// A page that is live there stays; one that is not can't go live there.
func TestEntryThatIsNotLiveCannotTakeAReservedAddress(t *testing.T) {
	const reason = "slug would take over a content list or a language home page"
	app, pool := germanSwitchedOff(t)
	editor := tokenFor(t, pool, "editor")
	usePrefix := func(t *testing.T, prefix string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE languages SET url_prefix = $1 WHERE code = 'de'`, prefix); err != nil {
			t.Fatal(err)
		}
	}
	request := func(t *testing.T, path string, body map[string]any) (int, []byte) {
		t.Helper()
		return apiRequest(t, app, http.MethodPost, "/api/v1/admin/"+path, editor, body)
	}
	must := func(t *testing.T, want int, path string, body map[string]any) []byte {
		t.Helper()
		status, raw := request(t, path, body)
		if status != want {
			t.Fatalf("%s %v = %d %s, want %d", path, body, status, raw, want)
		}
		return raw
	}
	refused := func(t *testing.T, status int, raw []byte) {
		t.Helper()
		var problem struct {
			Errors []struct{ Field, Message string }
		}
		if err := json.Unmarshal(raw, &problem); err != nil {
			t.Fatal(err)
		}
		if status != http.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != "slug" || problem.Errors[0].Message != reason {
			t.Errorf("answer = %d %s, want 422 on slug", status, raw)
		}
	}
	later := time.Now().Add(time.Hour)
	draft := func(t *testing.T) uuid.UUID { return draftPageIn(t, app, editor, "en", "de") }
	for _, tc := range []struct {
		name string
		// make creates the page before German uses /de/, take tries to put it live
		// there, and want is its status after that.
		make func(t *testing.T) uuid.UUID
		take func(t *testing.T, id uuid.UUID)
		want string
	}{
		{"publish", draft, func(t *testing.T, id uuid.UUID) {
			status, raw := request(t, "entries/"+id.String()+"/status", map[string]any{"status": "published"})
			refused(t, status, raw)
		}, "draft"},
		{"schedule", draft, func(t *testing.T, id uuid.UUID) {
			status, raw := request(t, "entries/"+id.String()+"/status", map[string]any{"status": "scheduled", "publish_at": later})
			refused(t, status, raw)
		}, "draft"},
		{"schedule that is due", func(t *testing.T) uuid.UUID {
			id := draft(t)
			must(t, http.StatusOK, "entries/"+id.String()+"/status", map[string]any{"status": "scheduled", "publish_at": later})
			return id
		}, func(t *testing.T, id uuid.UUID) {
			if _, err := pool.Exec(t.Context(), `UPDATE entries SET publish_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
			workScheduler(t, pool)
		}, "draft"},
		{"bulk publish", draft, func(t *testing.T, id uuid.UUID) {
			raw := must(t, http.StatusOK, "entries/bulk", map[string]any{"ids": []uuid.UUID{id}, "action": "status", "status": "published"})
			var out struct{ Results []content.BulkResult }
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Results) != 1 || out.Results[0].OK || out.Results[0].Error != reason {
				t.Errorf("bulk publish = %s, want the reason", raw)
			}
		}, "draft"},
		{"release", func(t *testing.T) uuid.UUID {
			id := draft(t)
			releaseID := decodeData[struct{ ID uuid.UUID }](t, must(t, http.StatusCreated, "releases", map[string]any{"name": "Reserved"})).ID
			must(t, http.StatusOK, "releases/"+releaseID.String()+"/entries", map[string]any{"entry_id": id})
			return id
		}, func(t *testing.T, id uuid.UUID) {
			var releaseID uuid.UUID
			if err := pool.QueryRow(t.Context(), `SELECT release_id FROM release_entries WHERE entry_id = $1`, id).Scan(&releaseID); err != nil {
				t.Fatal(err)
			}
			if status, raw := request(t, "releases/"+releaseID.String()+"/publish", nil); status != http.StatusConflict || !strings.Contains(string(raw), reason) {
				t.Errorf("publish the release = %d %s, want 409 with the reason", status, raw)
			}
		}, "draft"},
		{"restore from the trash", func(t *testing.T) uuid.UUID {
			id := draft(t)
			must(t, http.StatusOK, "entries/"+id.String()+"/status", map[string]any{"status": "trash"})
			return id
		}, func(t *testing.T, id uuid.UUID) {
			status, raw := request(t, "entries/"+id.String()+"/status", map[string]any{"status": "published"})
			refused(t, status, raw)
		}, "trash"},
		{"working draft folded into a scheduled entry", func(t *testing.T) uuid.UUID {
			id := publishedPageIn(t, app, editor, "en", "guests")
			if status, raw := putEntry(t, app, pool, id, editor,
				map[string]any{"type": "page", "slug": "de", "lang": "en", "title": "Guests"}); status != http.StatusOK {
				t.Fatalf("save the working draft: %d %s", status, raw)
			}
			return id
		}, func(t *testing.T, id uuid.UUID) {
			status, raw := request(t, "entries/"+id.String()+"/status", map[string]any{"status": "scheduled", "publish_at": later})
			refused(t, status, raw)
		}, "published"},
		{"working draft folded into a draft", func(t *testing.T) uuid.UUID {
			id := publishedPageIn(t, app, editor, "en", "guests")
			if status, raw := putEntry(t, app, pool, id, editor,
				map[string]any{"type": "page", "slug": "de", "lang": "en", "title": "Guests"}); status != http.StatusOK {
				t.Fatalf("save the working draft: %d %s", status, raw)
			}
			return id
		}, func(t *testing.T, id uuid.UUID) {
			must(t, http.StatusOK, "entries/"+id.String()+"/status", map[string]any{"status": "draft"})
			status, raw := request(t, "entries/"+id.String()+"/status", map[string]any{"status": "published"})
			refused(t, status, raw)
		}, "draft"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usePrefix(t, "deutsch")
			id := tc.make(t)
			t.Cleanup(func() {
				if _, err := pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, id); err != nil {
					t.Error(err)
				}
			})
			usePrefix(t, "de")
			tc.take(t, id)
			var status string
			if err := pool.QueryRow(t.Context(), `SELECT status FROM entries WHERE id = $1`, id).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != tc.want {
				t.Errorf("status = %s, want %s", status, tc.want)
			}
		})
	}

	t.Run("a live entry stays", func(t *testing.T) {
		usePrefix(t, "deutsch")
		id := publishedPageIn(t, app, editor, "en", "de")
		usePrefix(t, "de")
		setStatus(t, app, editor, id, map[string]any{"status": "published"})
		if status, raw := putLive(t, app, pool, id, editor,
			map[string]any{"type": "page", "slug": "de", "lang": "en", "title": "A new title"}); status != http.StatusOK {
			t.Errorf("publish a change = %d %s, want 200", status, raw)
		}
	})
}
