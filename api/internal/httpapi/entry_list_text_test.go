package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestAdminEntryListKeepsLargeTextsWhole(t *testing.T) {
	app, pool := testApp(t)
	authStore := auth.NewStore(pool)
	admin, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Administrator", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	token, _, err := authStore.CreateToken(t.Context(), admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	prefix := "admin-text-" + uuid.NewString()[:8]
	for i, size := range []int{600 * 1024, 600 * 1024} {
		slug := prefix + string(rune('a'+i))
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, updated_at)
			VALUES (gen_random_uuid(), 'post', $1, 'en', gen_random_uuid(), 'draft', $1,
				jsonb_build_array(jsonb_build_object('_type', 'block', 'children', jsonb_build_array(jsonb_build_object('_type', 'span', 'text', repeat('x', $2))))),
				'2026-01-01T00:00:00Z'::timestamptz + $3::int * interval '1 second')`,
			slug, size, i); err != nil {
			t.Fatalf("insert entry: %v", err)
		}
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?q="+prefix+"&limit=10", token, nil)
	if status != http.StatusOK {
		t.Fatalf("admin entries status = %d body %s, want 200", status, raw)
	}
	var page struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("decode admin entries: %v", err)
	}
	if len(page.Data) != 2 {
		t.Fatalf("admin entries returned %d rows, want 2", len(page.Data))
	}
	for i, row := range page.Data {
		if len(row["body"]) < 600*1024 {
			t.Errorf("admin row %d body length = %d, want the whole large text", i, len(row["body"]))
		}
		if _, omitted := row["body_omitted"]; omitted {
			t.Errorf("admin row %d carries body_omitted", i)
		}
	}
}
