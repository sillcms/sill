package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/media"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func shellApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	return httpapi.New(httpapi.Deps{
		Pool:         pool,
		Store:        content.NewStore(pool, &testdb.Notifier{}),
		Auth:         auth.NewStore(pool),
		Media:        media.NewStore(pool, driver, &testdb.Notifier{}, testdb.Jobs(t, pool)),
		SiteSettings: settings.NewStore(pool, &testdb.Notifier{}),
	}), pool
}

// shellUser returns a new user of role and an API token for it.
func shellUser(t *testing.T, pool *pgxpool.Pool, role string) (uuid.UUID, string) {
	t.Helper()
	id := testdb.User(t, pool, role)
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), id, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return id, token
}

func shellEntry(t *testing.T, pool *pgxpool.Pool, typ, lang, status, title string, author uuid.UUID) {
	t.Helper()
	slug := "e-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, author_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, uuid.New(), typ, slug, lang, uuid.New(), status, title, author); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
}

func shellGet[T any](t *testing.T, app *fiber.App, path, token string, wantStatus int) T {
	t.Helper()
	status, raw := request(t, app, http.MethodGet, path, token, "")
	if status != wantStatus {
		t.Fatalf("GET %s = %d %s, want %d", path, status, raw, wantStatus)
	}
	var out struct {
		Data T `json:"data"`
	}
	if wantStatus == http.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}
	return out.Data
}

type countsBody struct {
	Lang         string `json:"lang"`
	Pages        int64  `json:"pages"`
	Posts        int64  `json:"posts"`
	AssignedToMe *int64 `json:"assigned_to_me"`
	OpenComments *int64 `json:"open_comments"`
}

func TestAdminCountsByLanguageAndAuthor(t *testing.T) {
	app, pool := shellApp(t)
	editor, editorToken := shellUser(t, pool, "editor")
	author, authorToken := shellUser(t, pool, "author")

	shellEntry(t, pool, "page", "en", "published", "About", editor)
	shellEntry(t, pool, "page", "en", "draft", "Contact", author)
	shellEntry(t, pool, "page", "en", "trash", "Old", author)
	shellEntry(t, pool, "post", "en", "published", "Hello", editor)
	shellEntry(t, pool, "post", "de", "published", "Hallo", author)

	tests := []struct {
		name, query, token string
		want               countsBody
	}{
		{"editor default language", "", editorToken, countsBody{Lang: "en", Pages: 2, Posts: 1}},
		{"editor german", "?lang=de", editorToken, countsBody{Lang: "de", Pages: 0, Posts: 1}},
		{"author sees own entries", "", authorToken, countsBody{Lang: "en", Pages: 1, Posts: 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := shellGet[countsBody](t, app, "/api/v1/admin/counts"+tc.query, tc.token, http.StatusOK)
			if got != tc.want {
				t.Errorf("counts = %+v, want %+v", got, tc.want)
			}
		})
	}

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/counts?lang=zz", editorToken, "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown lang = %d %s, want 422", status, raw)
	}
}

type searchBody struct {
	Lang    string `json:"lang"`
	Entries []struct {
		Title string `json:"title"`
		Lang  string `json:"lang"`
	} `json:"entries"`
	Media []struct {
		Filename string `json:"filename"`
		Alt      string `json:"alt"`
	} `json:"media"`
	Settings []struct {
		Key string `json:"key"`
	} `json:"settings"`
}

func TestAdminSearchEntriesMediaAndSettings(t *testing.T) {
	app, pool := shellApp(t)
	admin, adminToken := shellUser(t, pool, "administrator")
	author, authorToken := shellUser(t, pool, "author")
	_, contributorToken := shellUser(t, pool, "contributor")

	shellEntry(t, pool, "page", "en", "published", "Maintenance plan", admin)
	shellEntry(t, pool, "post", "en", "draft", "Maintenance notes", author)
	shellEntry(t, pool, "post", "de", "draft", "Maintenance auf Deutsch", admin)
	shellEntry(t, pool, "post", "en", "draft", "Unrelated", admin)
	mediaID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, alt, sha256, uploaded_by)
		VALUES ($1, $2, 'shot.png', 'image/png', 1, 'maintenance crew', 'x', $3)`, mediaID, "k-"+mediaID.String(), admin); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_translations (media_id, lang, alt) VALUES ($1, 'de', 'Wartungsteam')`, mediaID); err != nil {
		t.Fatal(err)
	}

	search := func(token, query string) searchBody {
		t.Helper()
		return shellGet[searchBody](t, app, "/api/v1/admin/search?"+query, token, http.StatusOK)
	}

	got := search(adminToken, "q=maintenance")
	if got.Lang != "en" || len(got.Entries) != 2 || len(got.Media) != 1 || got.Media[0].Alt != "maintenance crew" {
		t.Fatalf("admin search = %+v, want two en entries and the media item", got)
	}
	for _, e := range got.Entries {
		if e.Lang != "en" {
			t.Errorf("entry %q has lang %q, want en", e.Title, e.Lang)
		}
	}
	if len(got.Settings) != 1 || got.Settings[0].Key != "maintenance_mode" {
		t.Errorf("settings = %+v, want maintenance_mode", got.Settings)
	}

	got = search(adminToken, "q=icon")
	if len(got.Settings) != 1 || got.Settings[0].Key != "site_icon_id" {
		t.Errorf("icon settings search = %+v, want site_icon_id", got.Settings)
	}

	got = search(adminToken, "q=wartung&lang=de")
	if len(got.Media) != 1 || len(got.Entries) != 0 {
		t.Errorf("german search = %+v, want the media item by its german alt", got)
	}

	got = search(adminToken, "q=maintenance&limit=1&offset=1")
	if len(got.Entries) != 1 || len(got.Media) != 0 || len(got.Settings) != 0 {
		t.Errorf("second page = %+v, want one entry and nothing else", got)
	}

	got = search(authorToken, "q=maintenance")
	if len(got.Entries) != 1 || got.Entries[0].Title != "Maintenance notes" || len(got.Media) != 1 || len(got.Settings) != 0 {
		t.Errorf("author search = %+v, want own entry, media and no settings", got)
	}

	got = search(contributorToken, "q=maintenance")
	if len(got.Entries) != 0 || len(got.Media) != 0 || len(got.Settings) != 0 {
		t.Errorf("contributor search = %+v, want nothing", got)
	}

	for _, query := range []string{"q=", "q=" + url.QueryEscape("   "), "q=x&lang=zz", "q=" + strings.Repeat("a", content.MaxListQuery+1)} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/search?"+query, adminToken, "")
		if status != http.StatusUnprocessableEntity {
			t.Errorf("search?%s = %d %s, want 422", query, status, raw)
		}
	}
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/search?q=x&limit=nope", adminToken, "")
	if status != http.StatusBadRequest {
		t.Errorf("bad limit = %d %s, want 400", status, raw)
	}
}

func TestAdminSearchClampsLimit(t *testing.T) {
	app, pool := shellApp(t)
	admin, adminToken := shellUser(t, pool, "administrator")
	for i := range 105 {
		shellEntry(t, pool, "post", "en", "draft", fmt.Sprintf("Clamp %d", i), admin)
	}
	got := shellGet[searchBody](t, app, "/api/v1/admin/search?q=clamp&limit=500", adminToken, http.StatusOK)
	if len(got.Entries) != 100 {
		t.Errorf("limit=500 returned %d entries, want 100", len(got.Entries))
	}
	got = shellGet[searchBody](t, app, "/api/v1/admin/search?q=clamp", adminToken, http.StatusOK)
	if len(got.Entries) != 50 {
		t.Errorf("default limit returned %d entries, want 50", len(got.Entries))
	}
}

func TestAdminMaintenanceState(t *testing.T) {
	app, pool := shellApp(t)
	_, token := shellUser(t, pool, "contributor")
	type state struct {
		MaintenanceMode bool `json:"maintenance_mode"`
	}
	if got := shellGet[state](t, app, "/api/v1/admin/maintenance", token, http.StatusOK); got.MaintenanceMode {
		t.Errorf("maintenance_mode = true before it was switched on")
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, maintenance_mode) VALUES (true, true)`); err != nil {
		t.Fatal(err)
	}
	if got := shellGet[state](t, app, "/api/v1/admin/maintenance", token, http.StatusOK); !got.MaintenanceMode {
		t.Errorf("maintenance_mode = false after it was switched on")
	}
}

func TestForbiddenNamesRequiredCapability(t *testing.T) {
	app, pool := shellApp(t)
	_, token := shellUser(t, pool, "contributor")
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/media", token, "")
	if status != http.StatusForbidden {
		t.Fatalf("contributor GET /media = %d %s, want 403", status, raw)
	}
	var problem struct {
		Detail             string `json:"detail"`
		Code               string `json:"code"`
		RequiredCapability string `json:"required_capability"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Detail != "forbidden" || problem.Code != "forbidden" || problem.RequiredCapability != string(auth.CapMediaUpload) {
		t.Errorf("problem = %+v, want forbidden with required_capability %s", problem, auth.CapMediaUpload)
	}
}
