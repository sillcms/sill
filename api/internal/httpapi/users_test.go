package httpapi_test

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func createOAuthAccessToken(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, scopes []string) string {
	t.Helper()
	clientID := "http-test-" + uuid.NewString()
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'HTTP test', $2)`, clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	plaintext := "oauth-access-" + uuid.NewString()
	hash := sha256.Sum256([]byte(plaintext))
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_access_tokens (token_hash, user_id, client_id, scopes, expires_at) VALUES ($1, $2, $3, $4, now() + interval '1 hour')`, hash[:], userID, clientID, scopes); err != nil {
		t.Fatalf("create OAuth access token: %v", err)
	}
	return plaintext
}

func TestScopedOAuthTokenCannotCreatePersonalToken(t *testing.T) {
	app, pool := newApp(t)
	userID := testdb.User(t, pool, "editor")
	token := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapTokensManageOwn)})
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/tokens", token, `{"name":"escaped scope"}`); status != http.StatusForbidden {
		t.Fatalf("OAuth token created personal token: %d %s, want 403", status, body)
	}
}

func TestRevokeAllTokensAlsoRevokesOAuthTokens(t *testing.T) {
	app, pool := newApp(t)
	userID := testdb.User(t, pool, "editor")
	token := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapEntriesRead)})
	var clientID string
	if err := pool.QueryRow(t.Context(), `SELECT client_id FROM oauth_access_tokens WHERE user_id = $1`, userID).Scan(&clientID); err != nil {
		t.Fatalf("find OAuth client: %v", err)
	}
	refreshHash := sha256.Sum256([]byte("refresh-" + uuid.NewString()))
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at) VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour')`, refreshHash[:], uuid.New(), userID, clientID, []string{string(auth.CapEntriesRead)}); err != nil {
		t.Fatalf("create OAuth refresh token: %v", err)
	}
	path := "/api/v1/admin/users/" + userID.String() + "/tokens"
	if status, body := request(t, app, http.MethodDelete, path, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("revoke all = %d %s, want 204", status, body)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM oauth_access_tokens WHERE user_id = $1) + (SELECT count(*) FROM oauth_refresh_tokens WHERE user_id = $1)`, userID).Scan(&count); err != nil {
		t.Fatalf("count OAuth tokens: %v", err)
	}
	if count != 0 {
		t.Fatalf("OAuth tokens after revoke-all = %d, want 0", count)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", token, ""); status != http.StatusUnauthorized {
		t.Fatalf("OAuth access after revoke-all = %d, want 401", status)
	}
}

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
