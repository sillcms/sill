package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
)

// putEntry saves an entry with If-Match set to its current version.
func putEntry(t *testing.T, app *fiber.App, pool *pgxpool.Pool, id uuid.UUID, token string, body any) (int, []byte) {
	t.Helper()
	var version int
	if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&version); err != nil {
		t.Fatalf("read entry version: %v", err)
	}
	status, raw, _ := apiRequestHeader(t, app, http.MethodPut, "/api/v1/admin/entries/"+id.String(), token, body,
		http.Header{"If-Match": {strconv.Quote(strconv.Itoa(version))}})
	return status, raw
}

func revisionCount(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_revisions WHERE entry_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEntryPutVersionCheck(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "versioned-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "V1"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	e := decodeData[content.Entry](t, raw)
	if e.Version != 1 {
		t.Fatalf("new entry version = %d, want 1", e.Version)
	}
	path := "/api/v1/admin/entries/" + e.ID.String()
	edit := func(title string) map[string]any {
		return map[string]any{"type": "page", "slug": slug, "lang": "en", "title": title}
	}

	status, raw = apiRequest(t, app, http.MethodPut, path, editor, edit("No header"))
	if status != http.StatusPreconditionRequired {
		t.Fatalf("PUT without If-Match: %d %s, want 428", status, raw)
	}

	resp := putWithVersion(t, app, path, editor, `"1"`, edit("V2"))
	if resp.status != http.StatusOK || resp.etag != `"2"` {
		t.Fatalf("PUT at version 1: %d etag %q %s", resp.status, resp.etag, resp.body)
	}
	if got := decodeData[content.Entry](t, resp.body); got.Version != 2 || got.Title != "V2" {
		t.Fatalf("saved entry = version %d title %q, want 2 V2", got.Version, got.Title)
	}

	resp = putWithVersion(t, app, path, editor, `"1"`, edit("Stale"))
	if resp.status != http.StatusConflict {
		t.Fatalf("stale PUT: %d %s, want 409", resp.status, resp.body)
	}
	var problem struct {
		Code           string `json:"code"`
		CurrentVersion int    `json:"current_version"`
	}
	if err := json.Unmarshal(resp.body, &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "stale_version" || problem.CurrentVersion != 2 {
		t.Fatalf("stale problem = %+v, want stale_version at 2", problem)
	}
	status, raw = apiRequest(t, app, http.MethodGet, path, editor, nil)
	if got := decodeData[content.Entry](t, raw); status != http.StatusOK || got.Title != "V2" || got.Version != 2 {
		t.Fatalf("after stale PUT: %d title %q version %d, want V2 at 2", status, got.Title, got.Version)
	}

	status, raw = apiRequest(t, app, http.MethodPost, path+"/status", editor, map[string]any{"status": "published"})
	if got := decodeData[content.Entry](t, raw); status != http.StatusOK || got.Version != 3 {
		t.Fatalf("status change: %d version %d, want 3", status, got.Version)
	}
}

func TestEntryAutosaveSkipsRevision(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "autosave-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Start"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	e := decodeData[content.Entry](t, raw)
	path := "/api/v1/admin/entries/" + e.ID.String()

	resp := putWithVersion(t, app, path+"?autosave=1", editor, `"1"`,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Typing"})
	if resp.status != http.StatusOK || resp.etag != `"2"` {
		t.Fatalf("autosave: %d etag %q %s", resp.status, resp.etag, resp.body)
	}
	if n := revisionCount(t, pool, e.ID); n != 0 {
		t.Fatalf("autosave wrote %d revisions, want 0", n)
	}

	resp = putWithVersion(t, app, path, editor, `"2"`,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Saved"})
	if resp.status != http.StatusOK {
		t.Fatalf("save: %d %s", resp.status, resp.body)
	}
	if n := revisionCount(t, pool, e.ID); n != 1 {
		t.Fatalf("explicit save wrote %d revisions, want 1", n)
	}
}

type putResult struct {
	status int
	etag   string
	body   []byte
}

func putWithVersion(t *testing.T, app *fiber.App, path, token, ifMatch string, body any) putResult {
	t.Helper()
	status, raw, header := apiRequestHeader(t, app, http.MethodPut, path, token, body, http.Header{"If-Match": {ifMatch}})
	return putResult{status: status, etag: header.Get(fiber.HeaderETag), body: raw}
}
