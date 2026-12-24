package auth_test

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestOAuthCodeIsSingleUseAndScoped(t *testing.T) {
	pool := testdb.Open(t)
	userID := testdb.User(t, pool, "administrator")
	clientID := "test-client-" + uuid.NewString()
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris)
		VALUES ($1, $2, $3)`, clientID, "Test", []string{"https://agent.example/callback"}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	store := auth.NewStore(pool)
	user := &auth.User{ID: userID, Role: auth.RoleAdministrator}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	sessionID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, token_hash, user_id, expires_at) VALUES ($1, $2, $3, now() + interval '1 hour')`, sessionID, []byte("oauth-test-session"), user.ID); err != nil {
		t.Fatalf("create session: %v", err)
	}
	csrf, err := store.BeginOAuthAuthorization(t.Context(), user, sessionID, clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge)
	if err != nil {
		t.Fatalf("begin authorization: %v", err)
	}
	if err := store.ConsumeOAuthState(t.Context(), user, uuid.New(), clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge, csrf); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("consume state from another session: %v, want invalid token", err)
	}
	if err := store.ConsumeOAuthState(t.Context(), user, sessionID, clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge, csrf); err != nil {
		t.Fatalf("consume state: %v", err)
	}
	if err := store.ConsumeOAuthState(t.Context(), user, sessionID, clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge, csrf); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("second state consumption error = %v, want ErrInvalidToken", err)
	}
	code, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge)
	if err != nil {
		t.Fatalf("create authorization code: %v", err)
	}
	grant, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, "https://agent.example/callback", verifier)
	if err != nil {
		t.Fatalf("exchange authorization code: %v", err)
	}
	if grant.AccessToken == "" || grant.RefreshToken == "" {
		t.Fatal("token exchange returned an empty token")
	}
	resolved, err := store.ResolveOAuthToken(t.Context(), grant.AccessToken)
	if err != nil {
		t.Fatalf("resolve access token: %v", err)
	}
	if !resolved.Has(auth.CapEntriesRead) || resolved.Has(auth.CapUsersManage) {
		t.Fatalf("resolved token scopes = %v, want only entries:read", resolved.Scopes)
	}
	if _, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, "https://agent.example/callback", verifier); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("second code exchange error = %v, want ErrInvalidToken", err)
	}
	secondCode, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, "https://agent.example/callback", []string{string(auth.CapEntriesRead)}, challenge)
	if err != nil {
		t.Fatalf("create second authorization code: %v", err)
	}
	wrongVerifier := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"
	if _, err := store.ExchangeAuthorizationCode(t.Context(), secondCode, clientID, "https://agent.example/callback", wrongVerifier); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("wrong verifier error = %v, want ErrInvalidToken", err)
	}
	if _, err := store.ExchangeAuthorizationCode(t.Context(), secondCode, clientID, "https://agent.example/callback", verifier); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("code after wrong verifier error = %v, want ErrInvalidToken", err)
	}
}

func TestOAuthRejectsUnregisteredRedirectAndRoleScope(t *testing.T) {
	pool := testdb.Open(t)
	clientID := "validation-client-" + uuid.NewString()
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Validation', $2)`, clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	user := &auth.User{ID: testdb.User(t, pool, "contributor"), Role: auth.RoleContributor}
	challenge := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"
	if err := store.ValidateOAuthRequest(t.Context(), user, clientID, "https://evil.example/callback", []string{string(auth.CapEntriesRead)}, challenge); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("unregistered redirect error = %v, want ErrInvalidToken", err)
	}
	if err := store.ValidateOAuthRequest(t.Context(), user, clientID, "https://agent.example/callback", []string{string(auth.CapUsersManage)}, challenge); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("scope above role error = %v, want ErrInvalidToken", err)
	}
}

func TestOAuthRefreshReuseRevokesNewestToken(t *testing.T) {
	pool := testdb.Open(t)
	clientID := "rotation-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Rotation', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	user := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	code, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, redirectURI, []string{string(auth.CapEntriesRead)}, base64.RawURLEncoding.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatal(err)
	}
	newest, err := store.RotateRefreshToken(t.Context(), first.RefreshToken, clientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RotateRefreshToken(t.Context(), first.RefreshToken, clientID); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("replay error = %v, want ErrInvalidToken", err)
	}
	if _, err := store.RotateRefreshToken(t.Context(), newest.RefreshToken, clientID); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("newest token after replay error = %v, want ErrInvalidToken", err)
	}
	if _, err := store.ResolveOAuthToken(t.Context(), newest.AccessToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("newest access token after replay error = %v, want ErrInvalidToken", err)
	}
}

func TestOAuthReplayedCodeRevokesIssuedTokens(t *testing.T) {
	pool := testdb.Open(t)
	clientID := "replay-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Replay', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	user := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	scopes := []string{string(auth.CapEntriesRead)}
	code, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, redirectURI, scopes, challenge)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := store.RotateRefreshToken(t.Context(), first.RefreshToken, clientID)
	if err != nil {
		t.Fatal(err)
	}
	otherCode, err := store.CreateAuthorizationCode(t.Context(), user, uuid.Nil, clientID, redirectURI, scopes, challenge)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.ExchangeAuthorizationCode(t.Context(), otherCode, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("replayed code error = %v, want ErrInvalidToken", err)
	}
	for name, token := range map[string]string{"first": first.AccessToken, "rotated": rotated.AccessToken} {
		if _, err := store.ResolveOAuthToken(t.Context(), token); !errors.Is(err, auth.ErrInvalidToken) {
			t.Errorf("%s access token after code replay error = %v, want ErrInvalidToken", name, err)
		}
	}
	if _, err := store.RotateRefreshToken(t.Context(), rotated.RefreshToken, clientID); !errors.Is(err, auth.ErrInvalidToken) {
		t.Errorf("refresh token after code replay error = %v, want ErrInvalidToken", err)
	}
	if _, err := store.ResolveOAuthToken(t.Context(), other.AccessToken); err != nil {
		t.Errorf("access token from another code after replay: %v, want still valid", err)
	}
}

func TestOAuthGrantRevokedOnRoleDemotion(t *testing.T) {
	pool := testdb.Open(t)
	clientID := "demotion-client-" + uuid.NewString()
	testdb.User(t, pool, "administrator") // the last-admin guard refuses demoting the only admin
	userID := testdb.User(t, pool, "administrator")
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Demotion', $2)`, clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatal(err)
	}
	access := sha256.Sum256([]byte("access"))
	refresh := sha256.Sum256([]byte("refresh"))
	family := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_access_tokens (token_hash, user_id, client_id, scopes, expires_at) VALUES ($1, $2, $3, $4, now() + interval '1 hour')`, access[:], userID, clientID, []string{string(auth.CapEntriesRead)}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at) VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour')`, refresh[:], family, userID, clientID, []string{string(auth.CapEntriesRead)}); err != nil {
		t.Fatal(err)
	}
	code := sha256.Sum256([]byte("code" + clientID))
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_authorization_codes (code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at)
		VALUES ($1, $2, $3, 'https://agent.example/callback', $4, 'challenge', now() + interval '5 minutes')`, code[:], clientID, userID, []string{string(auth.CapEntriesRead)}); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	if _, err := store.UpdateUserRole(t.Context(), userID, auth.RoleEditor); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM oauth_access_tokens WHERE user_id = $1) + (SELECT count(*) FROM oauth_refresh_tokens WHERE user_id = $1)
		+ (SELECT count(*) FROM oauth_authorization_codes WHERE user_id = $1)`, userID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("OAuth tokens and codes after demotion = %d, want 0", count)
	}
}
