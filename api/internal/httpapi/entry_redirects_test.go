package httpapi

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func tokenFor(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, role), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func redirectAt(t *testing.T, pool *pgxpool.Pool, source string) (target string, status int, found bool) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT target, status FROM redirects WHERE source_path = $1`, source).Scan(&target, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return target, status, true
}

func TestAuthorEntryMoveCannotTouchEditorRedirect(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	tok := uuid.NewString()[:8]
	takedown := "/takedown-" + tok + "/"

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", editor,
		map[string]any{"source_path": takedown, "target": "/", "status": 451})
	if status != http.StatusCreated {
		t.Fatalf("editor redirect: %d %s", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
		map[string]any{"type": "page", "slug": "a-" + tok, "lang": "en", "title": "A"})
	if status != http.StatusCreated {
		t.Fatalf("author create: %d %s", status, raw)
	}
	e := decodeData[content.Entry](t, raw)
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", author,
		map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("author publish: %d %s", status, raw)
	}

	status, raw = putLive(t, app, pool, e.ID, author,
		map[string]any{"type": "page", "slug": "takedown-" + tok, "lang": "en", "title": "A"})
	if status != http.StatusUnprocessableEntity && status != http.StatusBadRequest {
		t.Fatalf("author move onto the 451 path = %d %s, want a validation error", status, raw)
	}
	if target, code, ok := redirectAt(t, pool, takedown); !ok || code != 451 || target != "/" {
		t.Fatalf("451 redirect after the author's move = %q %d found=%v, want / 451", target, code, ok)
	}

	// The editor may still move a page over a managed redirect.
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": "e-" + tok, "lang": "en", "title": "E"})
	if status != http.StatusCreated {
		t.Fatalf("editor create: %d %s", status, raw)
	}
	ed := decodeData[content.Entry](t, raw)
	apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+ed.ID.String()+"/status", editor, map[string]any{"status": "published"})
	if status, raw = putLive(t, app, pool, ed.ID, editor,
		map[string]any{"type": "page", "slug": "takedown-" + tok, "lang": "en", "title": "E"}); status != http.StatusOK {
		t.Fatalf("editor move onto the 451 path: %d %s", status, raw)
	}
	if _, _, ok := redirectAt(t, pool, takedown); ok {
		t.Fatal("editor move left a redirect away from the page's new path")
	}
}

func TestAuthorMoveDoesNotOverwriteRedirectAtOldPath(t *testing.T) {
	app, pool := testApp(t)
	author := tokenFor(t, pool, "author")
	tok := uuid.NewString()[:8]

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
		map[string]any{"type": "page", "slug": "a-" + tok, "lang": "en", "title": "A"})
	if status != http.StatusCreated {
		t.Fatalf("author create: %d %s", status, raw)
	}
	e := decodeData[content.Entry](t, raw)
	apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", author, map[string]any{"status": "published"})

	// A managed redirect shadows the page, so the page never served its old path.
	old := "/a-" + tok + "/"
	if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 451)`,
		uuid.New(), old); err != nil {
		t.Fatal(err)
	}
	if status, raw = putLive(t, app, pool, e.ID, author,
		map[string]any{"type": "page", "slug": "b-" + tok, "lang": "en", "title": "A"}); status != http.StatusOK {
		t.Fatalf("author move: %d %s", status, raw)
	}
	if target, code, _ := redirectAt(t, pool, old); code != 451 || target != "/" {
		t.Fatalf("redirect at the old path = %q %d, want / 451", target, code)
	}
}

func TestEntryPathCannotTakeReservedRoutes(t *testing.T) {
	app, pool := testApp(t)
	author := tokenFor(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"blog", "de"} {
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Taken"})
		if status != http.StatusUnprocessableEntity && status != http.StatusBadRequest {
			t.Fatalf("page slug %q = %d %s, want a validation error", slug, status, raw)
		}
	}
	// The same slugs are fine where they do not land on a reserved route.
	tok := uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
		map[string]any{"type": "post", "slug": "blog", "lang": "de", "title": "Post " + tok})
	if status != http.StatusCreated && status != http.StatusConflict {
		t.Fatalf("post slug blog = %d %s", status, raw)
	}

	// A page created at /blog/ before the rule existed must not redirect the
	// blog index when it moves.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `DELETE FROM entries WHERE type = 'page' AND lang = 'en' AND slug = 'blog'`); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, title, status, published_at)
		SELECT $1, 'page', 'blog', 'en', $1, id, 'Old blog page', 'published', now() FROM users WHERE role = 'author' LIMIT 1 RETURNING id`,
		uuid.New()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	editor := tokenFor(t, pool, "editor")
	if status, raw = putLive(t, app, pool, id, editor,
		map[string]any{"type": "page", "slug": "mine-" + tok, "lang": "en", "title": "Old blog page"}); status != http.StatusOK {
		t.Fatalf("move legacy blog page: %d %s", status, raw)
	}
	if target, code, ok := redirectAt(t, pool, "/blog/"); ok {
		t.Fatalf("blog index redirected to %q %d", target, code)
	}
}

func TestMovedPageHomeLeavesTheChosenHomepageAlone(t *testing.T) {
	testdb.Open(t)
	app, pool := testApp(t)
	author := tokenFor(t, pool, "author")
	home := publishedPageIn(t, app, author, "en", "home")
	start := publishedPageIn(t, app, tokenFor(t, pool, "editor"), "en", "start")
	rename := func(slug string) {
		t.Helper()
		if status, raw := putLive(t, app, pool, home, author,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Home"}); status != http.StatusOK {
			t.Fatalf("rename to %s: %d %s", slug, status, raw)
		}
	}
	for _, tc := range []struct {
		name   string
		chosen uuid.UUID
	}{{"another page", start}, {"the page itself", home}} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)
				ON CONFLICT (lang) DO UPDATE SET home_entry_id = $1`, tc.chosen); err != nil {
				t.Fatal(err)
			}
			rename("home-moved")
			if status, location, _ := visit(t, pool, "/"); status != http.StatusOK {
				t.Errorf("/ answers %d to %q, want the chosen homepage", status, location)
			}
			rename("home")
		})
	}

	// Without a chosen homepage the page was the homepage, so visitors follow it.
	if _, err := pool.Exec(t.Context(), `UPDATE site_language_settings SET home_entry_id = NULL`); err != nil {
		t.Fatal(err)
	}
	rename("home-moved")
	if target, _, _ := redirectAt(t, pool, "/"); target != "/home-moved/" {
		t.Errorf("redirect at / = %q, want /home-moved/", target)
	}
}
