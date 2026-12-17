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

// putLive saves an entry and, when the save went to a published entry's
// working draft, publishes the draft, returning the last response.
func putLive(t *testing.T, app *fiber.App, pool *pgxpool.Pool, id uuid.UUID, token string, body any) (int, []byte) {
	t.Helper()
	status, raw := putEntry(t, app, pool, id, token, body)
	if status != http.StatusOK || !decodeData[content.Entry](t, raw).HasDraft {
		return status, raw
	}
	resp := draftRequest(t, app, http.MethodPost, id, "/draft/publish", token, decodeData[content.Entry](t, raw).Version)
	return resp.status, resp.body
}

func draftRequest(t *testing.T, app *fiber.App, method string, id uuid.UUID, suffix, token string, version int) putResult {
	t.Helper()
	header := http.Header{}
	if version > 0 {
		header.Set("If-Match", strconv.Quote(strconv.Itoa(version)))
	}
	status, raw, h := apiRequestHeader(t, app, method, "/api/v1/admin/entries/"+id.String()+suffix, token, nil, header)
	return putResult{status: status, etag: h.Get(fiber.HeaderETag), body: raw}
}

// publicViews returns what the site and API consumers see for one entry: the
// Astro-facing endpoint and the public API. version is dropped because it
// counts admin saves, not public content.
func publicViews(t *testing.T, app *fiber.App, slug string) (int, map[string]any, int, map[string]any) {
	t.Helper()
	site, siteRaw, _ := apiRequestHeader(t, app, http.MethodGet, "/api/public/v1/entries/page/en/"+slug, "", nil, nil)
	api, apiRaw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/page/en/"+slug, "", nil)
	decode := func(raw []byte) map[string]any {
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		if data, ok := out["data"].(map[string]any); ok {
			delete(data, "version")
		}
		return out
	}
	return site, decode(siteRaw), api, decode(apiRaw)
}

func publishedPage(t *testing.T, app *fiber.App, token, slug, title string) content.Entry {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": title})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	e := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", token,
		map[string]any{"status": "published"})
	if status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
	return decodeData[content.Entry](t, raw)
}

func TestWorkingDraftStaysOffPublicSiteUntilPublished(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "live-" + uuid.NewString()[:8]
	newSlug := slug + "-moved"
	e := publishedPage(t, app, editor, slug, "Live title")
	siteStatus, siteBefore, apiStatus, apiBefore := publicViews(t, app, slug)
	if siteStatus != http.StatusOK || apiStatus != http.StatusOK {
		t.Fatalf("public reads before edit: site %d api %d", siteStatus, apiStatus)
	}

	edit := map[string]any{"type": "page", "slug": newSlug, "lang": "en", "title": "Draft title",
		"body": []any{map[string]any{"_type": "block", "children": []any{map[string]any{"text": "unpublished words"}}}}}
	status, raw := putEntry(t, app, pool, e.ID, editor, edit)
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	saved := decodeData[content.Entry](t, raw)
	if !saved.HasDraft || saved.Title != "Draft title" || saved.Version != e.Version+1 {
		t.Fatalf("draft save = has_draft %v title %q version %d, want draft title at %d", saved.HasDraft, saved.Title, saved.Version, e.Version+1)
	}

	siteStatus, siteAfter, apiStatus, apiAfter := publicViews(t, app, slug)
	if siteStatus != http.StatusOK || apiStatus != http.StatusOK {
		t.Fatalf("public reads after draft save: site %d api %d", siteStatus, apiStatus)
	}
	if b, a := mustJSON(t, siteBefore), mustJSON(t, siteAfter); b != a {
		t.Fatalf("site endpoint changed by a draft save:\nbefore %s\nafter  %s", b, a)
	}
	if b, a := mustJSON(t, apiBefore), mustJSON(t, apiAfter); b != a {
		t.Fatalf("public API changed by a draft save:\nbefore %s\nafter  %s", b, a)
	}
	if s, _, a, _ := publicViews(t, app, newSlug); s != http.StatusNotFound || a != http.StatusNotFound {
		t.Fatalf("draft slug is public: site %d api %d", s, a)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?type=page&lang=en", "", nil)
	if status != http.StatusOK {
		t.Fatalf("public list: %d %s", status, raw)
	}
	for _, listed := range decodeData[[]content.Entry](t, raw) {
		if listed.ID == e.ID && (listed.Title != "Live title" || listed.HasDraft) {
			t.Fatalf("public list shows the draft: %+v", listed)
		}
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+e.ID.String(), editor, nil)
	got := decodeData[content.Entry](t, raw)
	if status != http.StatusOK || !got.HasDraft || got.DraftUpdatedAt == nil || got.Title != "Draft title" || got.Slug != newSlug ||
		got.Live == nil || got.Live.Title != "Live title" || got.Live.Slug != slug {
		t.Fatalf("admin read = %d %+v, want the draft overlaid with its live fields", status, got)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?limit=100", editor, nil)
	found := false
	for _, row := range decodeData[[]content.Entry](t, raw) {
		if row.ID == e.ID {
			found = row.HasDraft && row.DraftUpdatedAt != nil
		}
	}
	if status != http.StatusOK || !found {
		t.Fatalf("admin list row for the entry lacks has_draft: %d %s", status, raw)
	}

	resp := draftRequest(t, app, http.MethodPost, e.ID, "/draft/publish", editor, 0)
	if resp.status != http.StatusPreconditionRequired {
		t.Fatalf("publish draft without If-Match: %d %s, want 428", resp.status, resp.body)
	}
	resp = draftRequest(t, app, http.MethodPost, e.ID, "/draft/publish", editor, e.Version)
	if resp.status != http.StatusConflict {
		t.Fatalf("publish draft with stale If-Match: %d %s, want 409", resp.status, resp.body)
	}
	if s, _, _, _ := publicViews(t, app, newSlug); s != http.StatusNotFound {
		t.Fatalf("stale publish made the draft public: %d", s)
	}
	resp = draftRequest(t, app, http.MethodPost, e.ID, "/draft/publish", editor, saved.Version)
	live := decodeData[content.Entry](t, resp.body)
	if resp.status != http.StatusOK || live.HasDraft || live.Title != "Draft title" || resp.etag != strconv.Quote(strconv.Itoa(saved.Version+1)) {
		t.Fatalf("publish draft: %d etag %s %s", resp.status, resp.etag, resp.body)
	}
	_, site, _, api := publicViews(t, app, newSlug)
	if site["data"].(map[string]any)["title"] != "Draft title" || api["data"] == nil {
		t.Fatalf("published draft not public: site %v api %v", site, api)
	}
	if target, code, ok := redirectAt(t, pool, "/"+slug+"/"); !ok || target != "/"+newSlug+"/" || code != 301 {
		t.Fatalf("redirect from the old slug = %q %d found=%v, want /%s/ 301", target, code, ok, newSlug)
	}
	var drafts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_drafts WHERE entry_id = $1`, e.ID).Scan(&drafts); err != nil || drafts != 0 {
		t.Fatalf("drafts left after publish = %d (%v), want 0", drafts, err)
	}
}

func TestDiscardWorkingDraft(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	e := publishedPage(t, app, editor, "discard-"+uuid.NewString()[:8], "Keep me")
	status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Throw away"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	saved := decodeData[content.Entry](t, raw)

	if resp := draftRequest(t, app, http.MethodDelete, e.ID, "/draft", editor, 0); resp.status != http.StatusPreconditionRequired {
		t.Fatalf("discard without If-Match: %d, want 428", resp.status)
	}
	if resp := draftRequest(t, app, http.MethodDelete, e.ID, "/draft", editor, e.Version); resp.status != http.StatusConflict {
		t.Fatalf("discard with stale If-Match: %d, want 409", resp.status)
	}
	resp := draftRequest(t, app, http.MethodDelete, e.ID, "/draft", editor, saved.Version)
	if resp.status != http.StatusOK || resp.etag != strconv.Quote(strconv.Itoa(saved.Version+1)) {
		t.Fatalf("discard: %d etag %s %s", resp.status, resp.etag, resp.body)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+e.ID.String(), editor, nil)
	if got := decodeData[content.Entry](t, raw); status != http.StatusOK || got.HasDraft || got.Title != "Keep me" {
		t.Fatalf("after discard admin read = %d %+v, want the live entry", status, got)
	}
	if resp := draftRequest(t, app, http.MethodDelete, e.ID, "/draft", editor, saved.Version+1); resp.status != http.StatusNotFound {
		t.Fatalf("discard with no draft: %d %s, want 404", resp.status, resp.body)
	}
}

func TestWorkingDraftRoutesCheckCapabilities(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	contributor := tokenFor(t, pool, "contributor")
	e := publishedPage(t, app, editor, "caps-"+uuid.NewString()[:8], "Editor page")
	status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Pending"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	version := decodeData[content.Entry](t, raw).Version

	for _, tc := range []struct {
		name, token, method, suffix string
	}{
		{"author publishes another's draft", author, http.MethodPost, "/draft/publish"},
		{"author discards another's draft", author, http.MethodDelete, "/draft"},
		{"contributor publishes", contributor, http.MethodPost, "/draft/publish"},
		{"contributor discards", contributor, http.MethodDelete, "/draft"},
	} {
		if resp := draftRequest(t, app, tc.method, e.ID, tc.suffix, tc.token, version); resp.status != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", tc.name, resp.status, resp.body)
		}
	}
	var drafts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_drafts WHERE entry_id = $1`, e.ID).Scan(&drafts); err != nil || drafts != 1 {
		t.Fatalf("draft after refused requests = %d (%v), want 1", drafts, err)
	}

	// An author publishes their own entry's draft.
	own := publishedPage(t, app, author, "own-"+uuid.NewString()[:8], "Own page")
	if status, raw := putLive(t, app, pool, own.ID, author, map[string]any{"type": "page", "slug": own.Slug, "lang": "en", "title": "Own edit"}); status != http.StatusOK {
		t.Fatalf("author publishes own draft: %d %s", status, raw)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
