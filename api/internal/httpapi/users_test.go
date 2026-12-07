package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestAdminManagesAnotherUsersTokens(t *testing.T) {
	app, pool := newApp(t)
	authStore := auth.NewStore(pool)
	editorID := testdb.User(t, pool, "editor")
	editorToken, _, err := authStore.CreateToken(t.Context(), editorID, "laptop", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	path := "/api/v1/admin/users/" + editorID.String() + "/tokens"
	otherPath := "/api/v1/admin/users/" + testdb.User(t, pool, "author").String() + "/tokens"

	if status, _ := request(t, app, http.MethodGet, otherPath, editorToken, ""); status != http.StatusForbidden {
		t.Fatalf("editor GET another user's tokens status = %d, want 403", status)
	}
	status, body := request(t, app, http.MethodGet, path, adminToken, "")
	var listed struct {
		Data []auth.Token `json:"data"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &listed) != nil || len(listed.Data) != 1 || listed.Data[0].Name != "laptop" {
		t.Fatalf("admin GET tokens = %d %s, want the editor's one token", status, body)
	}
	if status, _ := request(t, app, http.MethodDelete, otherPath, editorToken, ""); status != http.StatusForbidden {
		t.Fatalf("editor DELETE another user's tokens status = %d, want 403", status)
	}
	if status, body := request(t, app, http.MethodDelete, path, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("admin DELETE tokens = %d %s, want 204", status, body)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", editorToken, ""); status != http.StatusUnauthorized {
		t.Fatalf("revoked editor token status = %d, want 401", status)
	}
}

func TestRevokeAllTokensForUnknownUserIsNotFound(t *testing.T) {
	app, _ := newApp(t)
	path := "/api/v1/admin/users/" + uuid.NewString() + "/tokens"
	if status, body := request(t, app, http.MethodDelete, path, adminToken, ""); status != http.StatusNotFound {
		t.Fatalf("admin DELETE unknown user's tokens = %d %s, want 404", status, body)
	}
}

func TestLastAdministratorCannotBeRemoved(t *testing.T) {
	app, pool := newApp(t)
	var adminID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE role = 'administrator'`).Scan(&adminID); err != nil {
		t.Fatalf("find admin: %v", err)
	}
	userPath := "/api/v1/admin/users/" + adminID

	if status, body := request(t, app, http.MethodPut, userPath+"/role", adminToken, `{"role":"editor"}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("demote last admin = %d %s, want 422", status, body)
	}
	if status, body := request(t, app, http.MethodDelete, userPath, adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("delete last admin = %d %s, want 422", status, body)
	}

	second := testdb.User(t, pool, "administrator")
	if status, body := request(t, app, http.MethodPut, "/api/v1/admin/users/"+second.String()+"/role", adminToken, `{"role":"author"}`); status != http.StatusOK {
		t.Fatalf("demote second admin = %d %s, want 200", status, body)
	}
	third := testdb.User(t, pool, "administrator")
	if status, body := request(t, app, http.MethodDelete, "/api/v1/admin/users/"+third.String(), adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("delete third admin = %d %s, want 204", status, body)
	}
	var admins int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE role = 'administrator'`).Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("administrators = %d (%v), want 1", admins, err)
	}
}
