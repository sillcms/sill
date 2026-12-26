package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

// Each case revokes a family while a rotation of its newest refresh token is
// still uncommitted; the rotation's successor tokens must not survive.
func TestOAuthRevocationWaitsForInFlightRotation(t *testing.T) {
	tests := []struct {
		name   string
		replay func(ctx context.Context, store *auth.Store, code, firstRefresh, clientID, redirectURI, verifier string) error
	}{
		{name: "refresh reuse", replay: func(ctx context.Context, store *auth.Store, _, firstRefresh, clientID, _, _ string) error {
			_, err := store.RotateRefreshToken(ctx, firstRefresh, clientID)
			return err
		}},
		{name: "code replay", replay: func(ctx context.Context, store *auth.Store, code, _, clientID, redirectURI, verifier string) error {
			_, err := store.ExchangeAuthorizationCode(ctx, code, clientID, redirectURI, verifier)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			clientID := "race-client-" + uuid.NewString()
			redirectURI := "https://agent.example/callback"
			if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Race', $2)`, clientID, []string{redirectURI}); err != nil {
				t.Fatal(err)
			}
			store := auth.NewStore(pool)
			user := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
			verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
			digest := sha256.Sum256([]byte(verifier))
			scopes := []string{string(auth.CapEntriesRead)}
			code, err := store.CreateAuthorizationCode(ctx, user, uuid.Nil, clientID, redirectURI, scopes, base64.RawURLEncoding.EncodeToString(digest[:]))
			if err != nil {
				t.Fatal(err)
			}
			first, err := store.ExchangeAuthorizationCode(ctx, code, clientID, redirectURI, verifier)
			if err != nil {
				t.Fatal(err)
			}
			current, err := store.RotateRefreshToken(ctx, first.RefreshToken, clientID)
			if err != nil {
				t.Fatal(err)
			}
			currentHash := sha256.Sum256([]byte(current.RefreshToken))
			var familyID uuid.UUID
			if err := pool.QueryRow(ctx, `SELECT family_id FROM oauth_refresh_tokens WHERE token_hash = $1`, currentHash[:]).Scan(&familyID); err != nil {
				t.Fatal(err)
			}

			// The same steps RotateRefreshToken takes for the current token, held open.
			rotation, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rotation.Rollback(ctx) }()
			if err := auth.LockOAuthFamily(ctx, rotation, familyID); err != nil {
				t.Fatal(err)
			}
			if _, err := rotation.Exec(ctx, `UPDATE oauth_refresh_tokens SET used_at = now() WHERE token_hash = $1`, currentHash[:]); err != nil {
				t.Fatal(err)
			}
			successorAccess, successorRefresh := "successor-access-"+uuid.NewString(), "successor-refresh-"+uuid.NewString()
			accessHash, refreshHash := sha256.Sum256([]byte(successorAccess)), sha256.Sum256([]byte(successorRefresh))
			if _, err := rotation.Exec(ctx, `INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES ($1, $2, $3, $4, $5, now() + interval '15 minutes')`, accessHash[:], familyID, user.ID, clientID, scopes); err != nil {
				t.Fatal(err)
			}
			if _, err := rotation.Exec(ctx, `INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES ($1, $2, $3, $4, $5, now() + interval '1 day')`, refreshHash[:], familyID, user.ID, clientID, scopes); err != nil {
				t.Fatal(err)
			}

			replayed := make(chan error, 1)
			go func() { replayed <- tt.replay(ctx, store, code, first.RefreshToken, clientID, redirectURI, verifier) }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				var waiting int
				if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 || time.Now().After(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := rotation.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-replayed; !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("replay error = %v, want ErrInvalidToken", err)
			}

			if _, err := store.ResolveOAuthToken(ctx, successorAccess); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("successor access token after revocation error = %v, want ErrInvalidToken", err)
			}
			if _, err := store.RotateRefreshToken(ctx, successorRefresh, clientID); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("successor refresh token after revocation error = %v, want ErrInvalidToken", err)
			}
		})
	}
}

// An approval that waits for a role save checks the role after the wait, so
// it cannot approve a scope the role has just lost.
func TestOAuthApprovalChecksTheRoleAfterWaitingForItsSave(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := auth.NewStore(pool)
	admin := &auth.User{Role: auth.RoleAdministrator}
	role, err := store.CreateRole(ctx, admin, auth.RoleInput{Label: "Agents", Capabilities: []auth.Capability{auth.CapMenusManage}}, "")
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(ctx, uuid.NewString()+"@example.test", "Dana", role.Key)
	if err != nil {
		t.Fatal(err)
	}
	clientID, redirectURI := "approval-"+uuid.NewString(), "https://agent.example/callback"
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Approval', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	scopes := []string{string(auth.CapMenusManage)}

	// A role save holds the person and then the role, as UpdateRole does.
	saving, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = saving.Rollback(ctx) }()
	if _, err := saving.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := saving.Exec(ctx, `UPDATE roles SET capabilities = '{}' WHERE key = $1`, role.Key); err != nil {
		t.Fatal(err)
	}
	approved := make(chan error, 1)
	go func() {
		_, err := store.CreateAuthorizationCode(ctx, &user, uuid.Nil, clientID, redirectURI, scopes, base64.RawURLEncoding.EncodeToString(digest[:]))
		approved <- err
	}()
	waitForLockWaiter(t, ctx, pool, approved)
	if err := saving.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-approved; !errors.Is(err, auth.ErrInvalidToken) {
		t.Errorf("approval after the role lost the scope = %v, want ErrInvalidToken", err)
	}
}
