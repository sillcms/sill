package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/releases"
	"gocms/api/internal/testdb"
	"gocms/api/internal/webhooks"
	"gocms/api/openapi"
)

// The focus keyword is a note between editors, so nothing that leaves the admin
// may have it.
func TestFocusKeywordStaysInTheAdmin(t *testing.T) {
	const live, draft, unsaved = "zanzibar", "quokka", "marzipan"
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Store = content.NewStore(d.Pool, &testdb.Notifier{}).
			WithEntryEvents(webhooks.NewNotifier(testdb.Jobs(t, d.Pool), "https://example.test"))
		d.Releases = releases.NewStore(d.Pool, d.Store)
		d.LivePreviews = livepreview.NewStore()
	})
	_, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	const public = "/api/public/v1"
	body := func(keyword string) string {
		return `{"type":"post","slug":"tea","lang":"en","title":"Green tea","focus_keyword":"` + keyword + `"}`
	}
	must := func(what string, want int) func(status int, raw []byte) string {
		return func(status int, raw []byte) string {
			t.Helper()
			if status != want {
				t.Fatalf("%s = %d %s, want %d", what, status, raw, want)
			}
			return string(raw)
		}
	}
	must("webhook", http.StatusCreated)(request(t, app, http.MethodPost, "/api/v1/admin/webhooks", adminToken,
		`{"url":"https://hooks.example.com/sill","events":["entry.published"]}`))
	created := must("create", http.StatusCreated)(request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body(live)))
	e := tokenData[content.Entry](t, []byte(created))
	entry := "/api/v1/admin/entries/" + e.ID.String()
	must("publish", http.StatusOK)(request(t, app, http.MethodPost, entry+"/status", adminToken, `{"status":"published"}`))
	must("save draft", http.StatusOK)(sendJSON(t, app, http.MethodPut, entry, adminToken, json.RawMessage(body(draft)), `"2"`))
	if read := must("admin read", http.StatusOK)(request(t, app, http.MethodGet, entry, adminToken, "")); !strings.Contains(read, `"focus_keyword":"`+draft+`"`) {
		t.Fatalf("admin read = %s, want the focus keyword of the working draft", read)
	}

	link := tokenData[livePreview](t, []byte(must("share link", http.StatusCreated)(
		request(t, app, http.MethodPost, entry+"/preview-links", adminToken, `{}`))))
	pane := dataOf[livePreview](t, []byte(must("live preview", http.StatusOK)(
		cookieCall(t, app, http.MethodPut, livePreviewPath(e.ID), session, body(unsaved)))))
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	release := releaseByPOST(t, app, editor.token, "Tea release")
	addToRelease(t, app, editor.token, release.ID, e.ID, http.StatusOK)
	releaseLink := createReleaseLink(t, app, editor.token, release.ID)
	deliveries := testdb.QueuedArgs[json.RawMessage](t, pool, "webhook_delivery")
	if len(deliveries) != 1 {
		t.Fatalf("queued webhook deliveries = %d, want one for the publication", len(deliveries))
	}
	var payload string
	if err := pool.QueryRow(t.Context(), `SELECT payload::text FROM webhook_deliveries`).Scan(&payload); err != nil {
		t.Fatal(err)
	}

	get := func(path, token string) string {
		t.Helper()
		return must(path, http.StatusOK)(request(t, app, http.MethodGet, path, token, ""))
	}
	open := func(what, token string) string {
		t.Helper()
		return must(what, http.StatusOK)(request(t, app, http.MethodPost, public+"/preview", "", `{"token":"`+token+`"}`))
	}
	for what, answer := range map[string]string{
		"public entry":          get(public+"/entries/post/en/tea", ""),
		"public list":           get(public+"/entries?type=post&lang=en", ""),
		"public search":         get(public+"/search?lang=en&q=green", ""),
		"share link":            open("share link", link.Token),
		"release share link":    open("release share link", releaseLink.Token),
		"live preview":          open("live preview", pane.Token),
		"webhook job":           string(deliveries[0]),
		"webhook payload":       payload,
		"downloaded Markdown":   get(entry+"/export", adminToken),
		"public OpenAPI schema": string(openapi.Public),
	} {
		if !strings.Contains(answer, "tea") && what != "public OpenAPI schema" {
			t.Errorf("%s does not have the entry, so it proves nothing: %s", what, answer)
		}
		for _, secret := range []string{"focus_keyword", live, draft, unsaved} {
			if strings.Contains(answer, secret) {
				t.Errorf("%s contains %q: %s", what, secret, answer)
			}
		}
	}
	if found := get(public+"/search?lang=en&q="+live, ""); strings.Contains(found, "Green tea") {
		t.Errorf("a public search for the keyword finds the entry: %s", found)
	}
}

func TestFocusKeywordStaysOutOfTheWXRExport(t *testing.T) {
	const keyword = "zanzibar"
	app, pool, driver := newExportApp(t)
	createEntryWithStatus(t, app, `{"type":"post","slug":"tea","lang":"en","title":"Green tea","focus_keyword":"`+keyword+`"}`, "published")
	var stored int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE fields::text LIKE '%' || $1 || '%'`, keyword).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("entries with the keyword stored = %d (%v), want 1: the export has nothing to leave out", stored, err)
	}

	run := startExport(t, app, `{"format":"wxr"}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(file, []byte("Green tea")) {
		t.Fatalf("download = %d %s, want the entry", resp.StatusCode, file)
	}
	for _, secret := range []string{"focus_keyword", keyword} {
		if bytes.Contains(file, []byte(secret)) {
			t.Errorf("the WXR export contains %q: %s", secret, file)
		}
	}
}
