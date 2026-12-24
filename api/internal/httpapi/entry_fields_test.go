package httpapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/model"
	"gocms/api/internal/releases"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func withEvents(t *testing.T) func(*httpapi.Deps) {
	t.Helper()
	declare := func(key, pattern string) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", URLPattern: pattern, ListColumns: []string{"title"}}
	}
	m, err := model.New(
		declare("post", "/blog/{slug}"),
		declare("page", "/{slug}"),
		model.Type{
			Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar", Search: true,
			URLPattern: "/events/{slug}", ListColumns: []string{"title"},
			Fields: []model.Field{
				model.Text("venue").Required().MaxLength(120),
				model.Date("starts_on"),
				model.Text("cost_center").AdminOnly(),
			},
		},
		model.Type{
			Key: "talk", Label: "Talks", Singular: "talk", Plural: "talks", Icon: "mic", Search: true, ListColumns: []string{"title"},
			Fields: []model.Field{model.Text("venue"), model.Text("cost_center")},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return func(d *httpapi.Deps) {
		d.ContentModel = m
		d.Store = content.NewStore(d.Pool, &testdb.Notifier{}).WithModel(m)
		d.Terms = terms.NewStore(d.Pool, &testdb.Notifier{}).WithModel(m)
		d.Releases = releases.NewStore(d.Pool, d.Store)
	}
}

func TestEntryFieldsOverHTTP(t *testing.T) {
	app, pool := newApp(t, withEvents(t))
	const path = "/api/v1/admin/entries"
	body := func(slug, fields string) string {
		return `{"type":"event","slug":"` + slug + `","lang":"en","title":"Meetup","fields":` + fields + `}`
	}
	for _, tc := range []struct{ name, body, field string }{
		{"no venue", body("a", `{"starts_on":"2027-01-31"}`), "fields.venue"},
		{"venue of 121 characters", body("a", `{"venue":"`+strings.Repeat("a", 121)+`"}`), "fields.venue"},
		{"unknown key", body("a", `{"venue":"Hall","colour":"red"}`), "fields.colour"},
		{"undeclared type", strings.Replace(body("a", `{}`), "event", "recipe", 1), "type"},
	} {
		status, raw := request(t, app, http.MethodPost, path, adminToken, tc.body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+tc.field+`"`) {
			t.Errorf("%s = %d %s, want 422 on %s", tc.name, status, raw, tc.field)
		}
	}

	valid := `{"venue":"Hall","starts_on":"2027-01-31","cost_center":"C-7"}`
	status, raw := request(t, app, http.MethodPost, path, adminToken, body("meetup", valid))
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s, want 201", status, raw)
	}
	e := tokenData[content.Entry](t, raw)
	if !strings.Contains(string(raw), `"venue":"Hall"`) || !strings.Contains(string(raw), `"cost_center":"C-7"`) {
		t.Errorf("created entry = %s, want the fields sent", raw)
	}

	writer := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"),
		auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesEditAny)}})
	version := e.Version
	put := func(body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, path+"/"+e.ID.String(), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+writer)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"`+strconv.Itoa(version)+`"`)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK {
			version++
		}
		return resp.StatusCode, string(raw)
	}
	status, saved := put(body("meetup", `{"venue":"Barn"}`))
	if status != http.StatusOK || !strings.Contains(saved, `"venue":"Barn"`) {
		t.Fatalf("save with a write-only token = %d %s, want 200 with the new venue", status, saved)
	}
	if strings.Contains(saved, "cost_center") {
		t.Errorf("a token without entries:read got an admin-only field: %s", saved)
	}
	status, saved = put(body("meetup", `{"cost_center":"C-7"}`))
	if status != http.StatusUnprocessableEntity || !strings.Contains(saved, `"field":"fields.cost_center"`) {
		t.Errorf("admin-only field from a token without entries:read = %d %s, want 422", status, saved)
	}
	if status, raw = request(t, app, http.MethodPost, path+"/"+e.ID.String()+"/status", adminToken, `{"status":"published"}`); status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	status, raw = request(t, app, http.MethodGet, "/api/public/v1/entries/event/en/meetup", "", "")
	if status != http.StatusOK || strings.Contains(string(raw), "C-7") || !strings.Contains(string(raw), `"venue":"Barn"`) {
		t.Errorf("public entry = %d %s, want 200 with public fields only", status, raw)
	}

	// The talk type shows the field to everyone, so the change would clear it.
	version++ // Publishing moved it.
	status, saved = put(`{"type":"talk","slug":"meetup","lang":"en","title":"Meetup"}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(saved, `"field":"type"`) || strings.Contains(saved, "C-7") {
		t.Errorf("type change by a token without entries:read = %d %s, want 422 on type without the value", status, saved)
	}
}

// Keys belong to the user, whose tokens can have different rights.
func TestKeyedEntryCreateIsNotReplayedToATokenThatMayNotRead(t *testing.T) {
	app, pool := newApp(t, withEvents(t))
	users, editor := auth.NewStore(pool), testdb.User(t, pool, "editor")
	full := issue(t, users, editor, auth.NewToken{Name: "full"})
	writer := issue(t, users, editor, auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesCreate)}})
	create := func(token string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/entries",
			strings.NewReader(`{"type":"event","slug":"meetup","lang":"en","title":"Meetup","fields":{"venue":"Hall","cost_center":"C-7"}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "meetup")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	for _, attempt := range []string{"first", "repeated"} {
		if status, raw := create(full); status != http.StatusCreated || !strings.Contains(raw, "C-7") {
			t.Fatalf("%s create = %d %s, want 201 with every field", attempt, status, raw)
		}
	}
	if status, raw := create(writer); status != http.StatusUnprocessableEntity || strings.Contains(raw, "C-7") {
		t.Errorf("the same request by a token without entries:read = %d %s, want 422 without the stored answer", status, raw)
	}
}
