package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

type createdTokenBody struct {
	auth.Token
	Plaintext string `json:"token"`
}

func issue(t *testing.T, store *auth.Store, userID uuid.UUID, spec auth.NewToken) string {
	t.Helper()
	plaintext, _, err := store.IssueToken(t.Context(), userID, auth.Credential{}, spec)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return plaintext
}

func TestReadAccessTokenRefusesWrites(t *testing.T) {
	app, pool := newApp(t)
	token := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "reader", Access: auth.AccessRead})

	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/entries", token, ""); status != http.StatusOK {
		t.Fatalf("GET entries with a read token = %d %s, want 200", status, body)
	}
	for _, path := range []string{"/api/v1/admin/entries", "/api/v1/admin/tokens"} {
		if status, body := request(t, app, http.MethodPost, path, token, `{"name":"x"}`); status != http.StatusForbidden {
			t.Fatalf("POST %s with a read token = %d %s, want 403", path, status, body)
		}
	}
}

func TestScopedTokenIsLimitedToItsScopes(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	editorID := testdb.User(t, pool, "editor")
	other := issue(t, store, editorID, auth.NewToken{Name: "full"})
	var otherID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM api_tokens WHERE user_id = $1 AND name = 'full'`, editorID).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	token := issue(t, store, editorID, auth.NewToken{
		Name: "entries", Scopes: []string{string(auth.CapEntriesRead), string(auth.CapTokensManageOwn)},
	})

	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/entries", token, ""); status != http.StatusOK {
		t.Fatalf("GET entries within scope = %d %s, want 200", status, body)
	}
	refused := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/redirects"},
		{http.MethodPost, "/api/v1/admin/tokens"},
		{http.MethodPost, "/api/v1/admin/tokens/" + otherID.String() + "/rotate"},
		{http.MethodGet, "/api/v1/admin/sessions"},
	}
	for _, r := range refused {
		if status, body := request(t, app, r.method, r.path, token, `{}`); status != http.StatusForbidden {
			t.Errorf("%s %s with a scoped token = %d %s, want 403", r.method, r.path, status, body)
		}
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/redirects", other, ""); status != http.StatusOK {
		t.Fatalf("unscoped token GET redirects = %d, want 200", status)
	}
}

func TestTokenScopesCannotExceedTheRole(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	authorID := testdb.User(t, pool, "author")
	author := issue(t, store, authorID, auth.NewToken{Name: "author"})

	for _, body := range []string{
		`{"scopes":["users:manage"]}`,
		`{"scopes":["no:such"]}`,
		`{"scopes":[]}`,
		`{"access":"admin"}`,
	} {
		if status, out := request(t, app, http.MethodPost, "/api/v1/admin/tokens", author, body); status != http.StatusUnprocessableEntity {
			t.Errorf("create token %s = %d %s, want 422", body, status, out)
		}
	}

	editorID := testdb.User(t, pool, "editor")
	scoped := issue(t, store, editorID, auth.NewToken{Name: "redirects", Scopes: []string{string(auth.CapRedirectsManage)}})
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/redirects", scoped, ""); status != http.StatusOK {
		t.Fatalf("editor scoped token GET redirects = %d, want 200", status)
	}
	if _, err := store.UpdateUserRole(t.Context(), editorID, auth.RoleAuthor); err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/redirects", scoped, ""); status != http.StatusForbidden {
		t.Fatalf("scoped token after demotion GET redirects = %d, want 403", status)
	}
}

func TestRotateTokenReplacesTheSecret(t *testing.T) {
	app, pool := newApp(t)
	userID := testdb.User(t, pool, "editor")
	expires := time.Now().Add(48 * time.Hour)
	plaintext, old, err := auth.NewStore(pool).IssueToken(t.Context(), userID, auth.Credential{}, auth.NewToken{
		Name: "ci", ExpiresAt: &expires, Access: auth.AccessRead, Scopes: []string{string(auth.CapEntriesRead)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if old.Prefix != auth.TokenPrefix || old.Last4 != plaintext[len(plaintext)-4:] {
		t.Fatalf("prefix/last4 = %q/%q, want %q/%q", old.Prefix, old.Last4, auth.TokenPrefix, plaintext[len(plaintext)-4:])
	}
	if !old.ExpiresSoon {
		t.Fatal("token expiring in two days is not reported as expiring soon")
	}
	// A read token cannot rotate, so a full token of the same user does it.
	owner := issue(t, auth.NewStore(pool), userID, auth.NewToken{Name: "owner"})

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/tokens/"+old.ID.String()+"/rotate", owner, "")
	if status != http.StatusCreated {
		t.Fatalf("rotate = %d %s, want 201", status, body)
	}
	got := tokenData[createdTokenBody](t, body)
	if got.Plaintext == "" || got.Plaintext == plaintext || got.ID == old.ID {
		t.Fatalf("rotate returned %+v, want a new token", got)
	}
	if got.Name != "ci" || got.Access != auth.AccessRead || strings.Join(got.Scopes, ",") != string(auth.CapEntriesRead) {
		t.Fatalf("rotated token = %+v, want name, access and scopes kept", got.Token)
	}
	if got.ExpiresAt == nil || got.ExpiresAt.Before(time.Now().Add(47*time.Hour)) {
		t.Fatalf("rotated expires_at = %v, want the two-day lifetime again", got.ExpiresAt)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", plaintext, ""); status != http.StatusUnauthorized {
		t.Fatalf("old secret after rotation = %d, want 401", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", got.Plaintext, ""); status != http.StatusOK {
		t.Fatalf("new secret after rotation = %d, want 200", status)
	}

	otherOwner := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "other"})
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/tokens/"+got.ID.String()+"/rotate", otherOwner, ""); status != http.StatusNotFound {
		t.Fatalf("rotating another user's token = %d, want 404", status)
	}
}

func TestRenameTokenAndSiteWideList(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	userID := testdb.User(t, pool, "editor")
	plaintext, tok, err := store.IssueToken(t.Context(), userID, auth.Credential{}, auth.NewToken{Name: "old name"})
	if err != nil {
		t.Fatal(err)
	}
	if tok.ExpiresSoon {
		t.Fatal("token without an expiry is reported as expiring soon")
	}
	path := "/api/v1/admin/tokens/" + tok.ID.String()
	if status, _ := request(t, app, http.MethodPatch, path, adminToken, `{"name":"stolen"}`); status != http.StatusNotFound {
		t.Fatalf("renaming another user's token = %d, want 404", status)
	}
	status, body := request(t, app, http.MethodPatch, path, plaintext, `{"name":" deploy bot "}`)
	if status != http.StatusOK || tokenData[auth.Token](t, body).Name != "deploy bot" {
		t.Fatalf("rename = %d %s, want 200 with the trimmed name", status, body)
	}

	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/users/tokens", plaintext, ""); status != http.StatusForbidden {
		t.Fatalf("editor site-wide token list = %d, want 403", status)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/users/tokens?limit=100", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("site-wide token list = %d %s, want 200", status, body)
	}
	var listed struct {
		Data []auth.OwnedToken `json:"data"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, owned := range listed.Data {
		if owned.ID == tok.ID {
			found = owned.Name == "deploy bot" && owned.OwnerName == "Test" && owned.OwnerEmail == userID.String()+"@example.test"
		}
	}
	if !found {
		t.Fatalf("site-wide list %s does not show the renamed token with its owner", body)
	}
}

func tokenData[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var envelope struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode response %s: %v", raw, err)
	}
	return envelope.Data
}

func TestRotateRetryWithTheSameKeyDoesNotRotateAgain(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin, _, err := store.ResolveToken(t.Context(), adminToken)
	if err != nil {
		t.Fatal(err)
	}
	_, tok, err := store.IssueToken(t.Context(), admin.ID, auth.Credential{}, auth.NewToken{Name: "automation"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/tokens/" + tok.ID.String() + "/rotate"

	status, body, _ := keyedPost(t, app, path, "rotate-1", "")
	if status != http.StatusCreated {
		t.Fatalf("rotate = %d %s, want 201", status, body)
	}
	replacement := tokenData[createdTokenBody](t, body)
	status, body, _ = keyedPost(t, app, path, "rotate-1", "")
	if status != http.StatusConflict || strings.Contains(string(body), auth.TokenPrefix) {
		t.Fatalf("retried rotate = %d %s, want 409 without a secret", status, body)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", replacement.Plaintext, ""); status != http.StatusOK {
		t.Fatalf("replacement after a retried rotate = %d, want 200", status)
	}
}
