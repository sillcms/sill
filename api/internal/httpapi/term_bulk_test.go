package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/terms"
)

func TestTermAdminListAndBulkRoutes(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}

	create := func(name string) terms.Term {
		t.Helper()
		body := map[string]any{"taxonomy": "tag", "lang": "en", "slug": termSlug("t"), "name": name}
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", token, body)
		if status != fiber.StatusCreated {
			t.Fatalf("create %s status = %d body %s", name, status, raw)
		}
		return decodeData[terms.Term](t, raw)
	}
	// testApp shares its database with other tests, so lists filter on a name marker.
	marker := termSlug("marker")
	first, second, third := create(marker+" bulk 1"), create(marker+" bulk 2"), create(marker+" other")

	list := func(query string) ([]terms.AdminTerm, int64) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms?"+query, token, nil)
		if status != fiber.StatusOK {
			t.Fatalf("list %s status = %d body %s", query, status, raw)
		}
		var page struct {
			Data  []terms.AdminTerm `json:"data"`
			Total int64             `json:"total"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		return page.Data, page.Total
	}
	if got, total := list("q=" + marker + "+bulk&unused=true&limit=1"); len(got) != 1 || total != 2 {
		t.Fatalf("search page = %d terms, total %d, want 1 and 2", len(got), total)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms?unused=maybe", token, nil); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("unused=maybe status = %d body %s, want 422", status, raw)
	}

	ids := map[string]any{"term_ids": []uuid.UUID{third.ID, second.ID, first.ID}}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms/move", token, ids); status != fiber.StatusNoContent {
		t.Fatalf("move status = %d body %s, want 204", status, raw)
	}
	got, _ := list("q=" + marker)
	if len(got) != 3 || got[0].ID != third.ID || got[2].ID != first.ID {
		t.Fatalf("order after move = %+v", got)
	}

	translate := map[string]any{"term_ids": []uuid.UUID{first.ID}, "lang": "de"}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms/bulk-translate", token, translate)
	if status != fiber.StatusOK {
		t.Fatalf("bulk translate status = %d body %s, want 200", status, raw)
	}
	created := decodeData[[]terms.Term](t, raw)
	if len(created) != 1 || created[0].TranslationGroup != first.TranslationGroup || created[0].Lang != "de" {
		t.Fatalf("bulk translate created %+v", created)
	}
	if got, _ := list("lang=en&q=" + marker + "+bulk+1"); len(got) != 1 || len(got[0].Languages) != 2 {
		t.Fatalf("languages after translate = %+v, want de and en", got)
	}

	remove := map[string]any{"term_ids": []uuid.UUID{first.ID, second.ID}}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms/bulk-delete", token, remove); status != fiber.StatusNoContent {
		t.Fatalf("bulk delete status = %d body %s, want 204", status, raw)
	}
	if got, total := list("lang=en&q=" + marker); total != 1 || got[0].ID != third.ID {
		t.Fatalf("after bulk delete = %+v total %d, want only %s", got, total, third.ID)
	}
	if status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms/bulk-delete", token, map[string]any{"term_ids": []uuid.UUID{}}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("empty bulk delete status = %d, want 422", status)
	}
}
