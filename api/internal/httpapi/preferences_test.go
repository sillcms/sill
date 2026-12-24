package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestPreferencesAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	token := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Prefs", role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	get := func(tok string) auth.Preferences {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/me/preferences", tok, nil)
		if status != fiber.StatusOK {
			t.Fatalf("get = %d %s, want 200", status, raw)
		}
		var out struct{ Data auth.Preferences }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return out.Data
	}
	contributor := token(auth.RoleContributor)
	other := token(auth.RoleAdministrator)

	empty := auth.Preferences{HomeSections: []auth.HomeSection{}}
	if got := get(contributor); !reflect.DeepEqual(got, empty) {
		t.Fatalf("unsaved preferences = %+v, want %+v", got, empty)
	}

	want := auth.Preferences{
		AdminLocale:     "he",
		HomeSections:    []auth.HomeSection{{ID: "drafts", Visible: true}, {ID: "recent-activity", Visible: false}},
		EditorFocusMode: true,
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/me/preferences", contributor, want); status != fiber.StatusOK {
		t.Fatalf("put = %d %s, want 200", status, raw)
	}
	if got := get(contributor); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved preferences = %+v, want %+v", got, want)
	}
	if got := get(other); !reflect.DeepEqual(got, empty) {
		t.Fatalf("another user's preferences = %+v, want the defaults", got)
	}

	replaced := auth.Preferences{AdminLocale: "en-US", HomeSections: []auth.HomeSection{{ID: "drafts", Visible: false}}}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/me/preferences", contributor, replaced); status != fiber.StatusOK {
		t.Fatalf("second put = %d %s, want 200", status, raw)
	}
	if got := get(contributor); !reflect.DeepEqual(got, replaced) {
		t.Fatalf("replaced preferences = %+v, want %+v", got, replaced)
	}

	for name, body := range map[string]any{
		"unknown key":       map[string]any{"admin_locale": "he", "user_id": uuid.NewString()},
		"bad locale":        map[string]any{"admin_locale": "<script>"},
		"duplicate section": map[string]any{"home_sections": []map[string]any{{"id": "drafts", "visible": true}, {"id": "drafts", "visible": false}}},
		"bad section id":    map[string]any{"home_sections": []map[string]any{{"id": "Drafts!", "visible": true}}},
		"wrong type":        map[string]any{"home_sections": "drafts"},
		"missing visible":   map[string]any{"home_sections": []map[string]any{{"id": "drafts"}}},
		"null visible":      map[string]any{"home_sections": []map[string]any{{"id": "drafts", "visible": nil}}},
		"null sections":     map[string]any{"admin_locale": "he", "home_sections": nil},
		"null locale":       map[string]any{"admin_locale": nil},
		"null focus mode":   map[string]any{"editor_focus_mode": nil},
	} {
		if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/me/preferences", contributor, body); status != fiber.StatusUnprocessableEntity {
			t.Errorf("%s: put = %d %s, want 422", name, status, raw)
		}
		if status, raw := apiRequest(t, app, http.MethodPatch, "/api/v1/admin/me/preferences", contributor, body); status != fiber.StatusUnprocessableEntity {
			t.Errorf("%s: patch = %d %s, want 422", name, status, raw)
		}
	}
	if got := get(contributor); !reflect.DeepEqual(got, replaced) {
		t.Fatalf("preferences after rejected writes = %+v, want %+v", got, replaced)
	}

	if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/admin/me/preferences", "", nil); status != fiber.StatusUnauthorized {
		t.Fatalf("anonymous get = %d, want 401", status)
	}
}

// Each client read the preferences before the other wrote, as two tabs do.
func TestPreferencesPatchKeepsAnotherClientsChange(t *testing.T) {
	app, pool := testApp(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Prefs", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := store.CreateToken(t.Context(), u.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/admin/me/preferences"
	want := auth.Preferences{HomeSections: []auth.HomeSection{}}
	for _, step := range []struct {
		body  map[string]any
		apply func()
	}{
		{map[string]any{"editor_focus_mode": true}, func() { want.EditorFocusMode = true }},
		{map[string]any{"admin_locale": "he"}, func() { want.AdminLocale = "he" }},
		{map[string]any{"home_sections": []map[string]any{{"id": "drafts", "visible": false}}},
			func() { want.HomeSections = []auth.HomeSection{{ID: "drafts", Visible: false}} }},
		{map[string]any{"editor_focus_mode": false}, func() { want.EditorFocusMode = false }},
		{map[string]any{"home_sections": []any{}}, func() { want.HomeSections = []auth.HomeSection{} }},
		{map[string]any{}, func() {}},
	} {
		step.apply()
		status, raw := apiRequest(t, app, http.MethodPatch, path, tok, step.body)
		if got := decodeData[auth.Preferences](t, raw); status != fiber.StatusOK || !reflect.DeepEqual(got, want) {
			t.Fatalf("patch %v = %d %s, want %+v", step.body, status, raw, want)
		}
		if _, raw := apiRequest(t, app, http.MethodGet, path, tok, nil); !reflect.DeepEqual(decodeData[auth.Preferences](t, raw), want) {
			t.Fatalf("stored after patch %v = %s, want %+v", step.body, raw, want)
		}
	}
}
