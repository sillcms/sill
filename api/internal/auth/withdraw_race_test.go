package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

// Withdrawing an app, or all of a user's tokens, waits for a refresh in flight,
// deletes what it issued, and ends a sign-in code that was not used yet.
func TestWithdrawnAccessDoesNotComeBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		revoke func(ctx context.Context, store *auth.Store, userID uuid.UUID, clientID string) error
	}{
		{"one app", func(ctx context.Context, store *auth.Store, userID uuid.UUID, clientID string) error {
			return store.RevokeOAuthGrant(ctx, userID, clientID)
		}},
		{"all tokens", func(ctx context.Context, store *auth.Store, userID uuid.UUID, _ string) error {
			return store.RevokeAllTokens(ctx, userID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			store := auth.NewStore(pool)
			clientID, redirectURI := "withdrawn-"+uuid.NewString(), "https://agent.example/callback"
			if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Withdrawn', $2)`, clientID, []string{redirectURI}); err != nil {
				t.Fatal(err)
			}
			user := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
			verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
			digest := sha256.Sum256([]byte(verifier))
			scopes := []string{string(auth.CapEntriesRead)}
			code := func() string {
				t.Helper()
				code, err := store.CreateAuthorizationCode(ctx, user, uuid.Nil, clientID, redirectURI, scopes, base64.RawURLEncoding.EncodeToString(digest[:]))
				if err != nil {
					t.Fatal(err)
				}
				return code
			}
			if _, err := store.ExchangeAuthorizationCode(ctx, code(), clientID, redirectURI, verifier); err != nil {
				t.Fatal(err)
			}
			unused := code()

			// What a refresh writes, held open before its commit.
			refresh, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = refresh.Rollback(ctx) }()
			if err := auth.HoldSignIns(ctx, refresh, user.ID, auth.Credential{}); err != nil {
				t.Fatal(err)
			}
			access, family := "in-flight-"+uuid.NewString(), uuid.New()
			hash := sha256.Sum256([]byte(access))
			for _, table := range []string{"oauth_access_tokens", "oauth_refresh_tokens"} {
				if _, err := refresh.Exec(ctx, `INSERT INTO `+table+` (token_hash, family_id, user_id, client_id, scopes, expires_at)
					VALUES ($1, $2, $3, $4, $5, now() + interval '15 minutes')`, hash[:], family, user.ID, clientID, scopes); err != nil {
					t.Fatal(err)
				}
			}
			revoked := make(chan error, 1)
			go func() { revoked <- tc.revoke(ctx, store, user.ID, clientID) }()
			waitForLockWaiter(t, ctx, pool, revoked)
			if err := refresh.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-revoked; err != nil {
				t.Fatal(err)
			}

			if _, err := store.ResolveOAuthToken(ctx, access); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("token refreshed during the withdrawal: %v, want ErrInvalidToken", err)
			}
			if _, err := store.RotateRefreshToken(ctx, access, clientID); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("refresh after the withdrawal: %v, want ErrInvalidToken", err)
			}
			if _, err := store.ExchangeAuthorizationCode(ctx, unused, clientID, redirectURI, verifier); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("code from before the withdrawal: %v, want ErrInvalidToken", err)
			}
		})
	}
}

func TestWithdrawingAnAppThatHasOnlyACode(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := auth.NewStore(pool)
	clientID, redirectURI := "code-only-"+uuid.NewString(), "https://agent.example/callback"
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Code only', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	user := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	code, err := store.CreateAuthorizationCode(ctx, user, uuid.Nil, clientID, redirectURI, []string{string(auth.CapEntriesRead)}, base64.RawURLEncoding.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeOAuthGrant(ctx, user.ID, clientID); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if _, err := store.ExchangeAuthorizationCode(ctx, code, clientID, redirectURI, verifier); !errors.Is(err, auth.ErrInvalidToken) {
		t.Errorf("code from before the withdrawal: %v, want ErrInvalidToken", err)
	}
	if err := store.RevokeOAuthGrant(ctx, user.ID, clientID); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("withdrawing it again: %v, want ErrNotFound", err)
	}
}
