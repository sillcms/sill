package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/content"
)

func createEventForPublicAPI(t *testing.T, app *fiber.App, slug, fields string) content.Entry {
	t.Helper()
	body := fmt.Sprintf(`{"type":"event","slug":%q,"lang":"en","title":%q,"fields":%s}`, slug, "Public "+slug, fields)
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body)
	if status != http.StatusCreated {
		t.Fatalf("create event %s = %d %s, want 201", slug, status, raw)
	}
	return tokenData[content.Entry](t, raw)
}

func publishForPublicAPI(t *testing.T, app *fiber.App, e content.Entry) {
	t.Helper()
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", adminToken, `{"status":"published"}`)
	if status != http.StatusOK {
		t.Fatalf("publish event %s = %d %s, want 200", e.Slug, status, raw)
	}
}

func publicPayload(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode public response %s: %v", raw, err)
	}
	return payload
}

func TestPublicAPICustomTypeFieldsFilterAndURL(t *testing.T) {
	app, _ := newApp(t, withEvents(t))
	event := createEventForPublicAPI(t, app, "launch", `{"venue":"Town Hall","cost_center":"secret-77"}`)
	publishForPublicAPI(t, app, event)

	status, raw := request(t, app, http.MethodGet, "/api/public/v1/entries/event/en/launch", "", "")
	if status != http.StatusOK {
		t.Fatalf("event detail status = %d, body %s", status, raw)
	}
	entry := publicPayload(t, raw)["data"].(map[string]any)
	fields, ok := entry["fields"].(map[string]any)
	if !ok || fields["venue"] != "Town Hall" {
		t.Fatalf("event fields = %v, want venue Town Hall", entry["fields"])
	}
	if len(fields) != 1 {
		t.Fatalf("event fields = %v, want only public fields", fields)
	}
	if strings.Contains(string(raw), "cost_center") || strings.Contains(string(raw), "secret-77") {
		t.Fatalf("event response = %s, want no admin-only field or value", raw)
	}
	if !strings.HasSuffix(entry["url"].(string), "/events/launch/") {
		t.Fatalf("event url = %v, want a /events/launch/ path", entry["url"])
	}

	postBody := `{"type":"post","slug":"launch-post","lang":"en","title":"Post with the same words"}`
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, postBody)
	if status != http.StatusCreated {
		t.Fatalf("create post = %d %s, want 201", status, raw)
	}
	publishForPublicAPI(t, app, tokenData[content.Entry](t, raw))

	status, raw = request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&type=event", "", "")
	if status != http.StatusOK {
		t.Fatalf("event list status = %d, body %s", status, raw)
	}
	list := publicPayload(t, raw)["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["slug"] != "launch" {
		t.Fatalf("type=event list = %v, want only the event", list)
	}

	status, raw = request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&type=recipe", "", "")
	if status != http.StatusOK {
		t.Fatalf("type=recipe status = %d body %s, want the compatibility empty list", status, raw)
	}
	if list := publicPayload(t, raw)["data"].([]any); len(list) != 0 {
		t.Fatalf("type=recipe list = %v, want empty", list)
	}
}

func TestPublicAPITypeWithoutPages(t *testing.T) {
	app, _ := newApp(t, withEvents(t))
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken,
		`{"type":"talk","slug":"keynote","lang":"en","title":"Keynote","fields":{"venue":"Annex"}}`)
	if status != http.StatusCreated {
		t.Fatalf("create talk = %d %s, want 201", status, raw)
	}
	publishForPublicAPI(t, app, tokenData[content.Entry](t, raw))

	status, raw = request(t, app, http.MethodGet, "/api/public/v1/entries/talk/en/keynote", "", "")
	if status != http.StatusOK {
		t.Fatalf("talk = %d %s, want 200", status, raw)
	}
	if url := publicPayload(t, raw)["data"].(map[string]any)["url"]; url != "" {
		t.Errorf("url of a type without pages = %q, want none", url)
	}
	status, raw = request(t, app, http.MethodGet, "/api/public/v1/search?lang=en&q=Keynote", "", "")
	if status != http.StatusOK || strings.Contains(string(raw), "keynote") {
		t.Errorf("search = %d %s, want no entry without a page to open", status, raw)
	}
}

func TestPublicAPIHidesUnpublishedCustomTypeEntriesEverywhere(t *testing.T) {
	app, pool := newApp(t, withEvents(t))
	made := map[string]content.Entry{}
	for _, status := range []string{"draft", "scheduled", "private", "trash"} {
		slug := status + "-event"
		entry := createEventForPublicAPI(t, app, slug, `{"venue":"Hidden `+status+`","cost_center":"hidden-cost"}`)
		made[status] = entry
	}
	published := createEventForPublicAPI(t, app, "open-event", `{"venue":"Hall"}`)
	publishForPublicAPI(t, app, published)
	future := time.Now().Add(24 * time.Hour)
	for status, entry := range made {
		if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = $2, publish_at = $3 WHERE id = $1`, entry.ID, status, future); err != nil {
			t.Fatalf("set %s: %v", status, err)
		}
	}

	for status, entry := range made {
		path := "/api/public/v1/entries/event/en/" + entry.Slug
		if code, raw := request(t, app, http.MethodGet, path, "", ""); code != http.StatusNotFound {
			t.Errorf("%s detail status = %d body %s, want 404", status, code, raw)
		}
		code, raw := request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&type=event", "", "")
		if code != http.StatusOK || strings.Contains(string(raw), entry.Slug) {
			t.Errorf("%s in list = %d %s, want absent", status, code, raw)
		}
		code, raw = request(t, app, http.MethodGet, "/api/public/v1/search?lang=en&q=Public", "", "")
		if code != http.StatusOK || strings.Contains(string(raw), entry.Slug) || !strings.Contains(string(raw), published.Slug) {
			t.Errorf("%s in search = %d %s, want only the published event", status, code, raw)
		}
	}
}

func TestPublicContentModelDropsAdminOnlyFields(t *testing.T) {
	app, _ := newApp(t, withEvents(t))
	get := func(etag string) (int, []byte, http.Header) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/public/v1/content-model", nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, raw, resp.Header
	}

	status, raw, header := get("")
	if status != http.StatusOK {
		t.Fatalf("public content model status = %d, body %s", status, raw)
	}
	payload := publicPayload(t, raw)["data"].(map[string]any)
	hash, _ := payload["model_hash"].(string)
	if hash == "" {
		t.Fatalf("public content model = %v, want model_hash", payload)
	}
	if got, want := header.Get("ETag"), `"`+hash+`"`; got != want {
		t.Fatalf("content model ETag = %q, want %q", got, want)
	}
	if !strings.Contains(string(raw), `"key":"venue"`) {
		t.Fatalf("public content model = %s, want venue", raw)
	}
	for _, item := range payload["types"].([]any) {
		// The talk type declares a public field with the same key.
		if typ := item.(map[string]any); typ["key"] == "event" && strings.Contains(fmt.Sprint(typ), "cost_center") {
			t.Fatalf("public event type = %v, want no admin-only field", typ)
		}
	}

	status, raw, _ = get(`"` + hash + `"`)
	if status != http.StatusNotModified || len(raw) != 0 {
		t.Fatalf("content model revalidation = %d %s, want an empty 304", status, raw)
	}
}

// A share link opens without an account, so it shows a draft or a release pin
// as visitors will see it.
func TestShareLinksHideAdminOnlyFields(t *testing.T) {
	app, _ := newApp(t, withEvents(t))
	post := func(path, token, body string) []byte {
		t.Helper()
		status, raw := request(t, app, http.MethodPost, path, token, body)
		if status != http.StatusOK && status != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, status, raw)
		}
		return raw
	}
	event := createEventForPublicAPI(t, app, "shared-draft", `{"venue":"Town Hall","cost_center":"secret-88"}`)
	const admin = "/api/v1/admin"
	release := admin + "/releases/" + tokenData[struct{ ID string }](t, post(admin+"/releases", adminToken, `{"name":"Preview"}`)).ID
	post(release+"/entries", adminToken, `{"entry_id":"`+event.ID.String()+`"}`)

	for _, path := range []string{admin + "/entries/" + event.ID.String() + "/preview-links", release + "/preview"} {
		link := tokenData[struct{ Token string }](t, post(path, adminToken, `{}`))
		opened := string(post("/api/public/v1/preview", "", `{"token":"`+link.Token+`"}`))
		if !strings.Contains(opened, `"venue":"Town Hall"`) || strings.Contains(opened, "cost_center") || strings.Contains(opened, "secret-88") {
			t.Errorf("link from %s shows %s, want the venue and no admin-only field", path, opened)
		}
	}
}
