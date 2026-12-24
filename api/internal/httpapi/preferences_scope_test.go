package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestPreferencesNeedOAuthScope(t *testing.T) {
	app, pool := newApp(t)
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	cookie := sessionCookie(t, login(t, app, email, sessionPassword)).Value
	const path = "/api/v1/admin/me/preferences"

	if r := cookieRequest(t, app, http.MethodPut, path, cookie, true, `{"admin_locale":"he"}`); r.StatusCode != http.StatusOK {
		t.Fatalf("session put = %d, want 200", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, path, cookie, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("session get = %d, want 200", r.StatusCode)
	}

	store := auth.NewStore(pool)
	var userID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	user := &auth.User{ID: userID, Role: auth.RoleEditor}
	clientID := "prefs-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Prefs', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	accessToken := func(scope auth.Capability) string {
		t.Helper()
		code, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, redirectURI, []string{string(scope)}, base64.RawURLEncoding.EncodeToString(digest[:]))
		if err != nil {
			t.Fatal(err)
		}
		grant, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
		if err != nil {
			t.Fatal(err)
		}
		return grant.AccessToken
	}
	bearer := func(method, token, body string) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	readOnly := accessToken(auth.CapEntriesRead)
	if status, raw := bearer(http.MethodGet, readOnly, ""); status != http.StatusForbidden {
		t.Fatalf("entries:read token get = %d %s, want 403", status, raw)
	}
	if status, raw := bearer(http.MethodPut, readOnly, `{"admin_locale":"en"}`); status != http.StatusForbidden {
		t.Fatalf("entries:read token put = %d %s, want 403", status, raw)
	}
	if status, raw := bearer(http.MethodPatch, readOnly, `{"admin_locale":"en"}`); status != http.StatusForbidden {
		t.Fatalf("entries:read token patch = %d %s, want 403", status, raw)
	}
	granted := accessToken(auth.CapPreferencesManageOwn)
	if status, raw := bearer(http.MethodGet, granted, ""); status != http.StatusOK || !strings.Contains(raw, `"admin_locale":"he"`) {
		t.Fatalf("preferences token get = %d %s, want 200 with the locale the session saved", status, raw)
	}
}
