package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

// waitForLockWaiter returns once some connection waits on a lock or done
// has a value, whichever comes first, or after five seconds.
func waitForLockWaiter(t *testing.T, ctx context.Context, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(done) == 0 && time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A password change revokes the session or token a request authenticated
// with while that request is still issuing a new credential. The issuance must
// wait for the revocation and then refuse, not leave a credential behind.
func TestIssuanceWaitsForInFlightRevocation(t *testing.T) {
	tests := []struct {
		name  string
		table string
		issue func(ctx context.Context, t *testing.T, store *auth.Store, pool *pgxpool.Pool, u auth.User) func() error
	}{
		{name: "API token from a revoked token", table: "api_tokens",
			issue: func(ctx context.Context, t *testing.T, store *auth.Store, _ *pgxpool.Pool, u auth.User) func() error {
				_, copied, err := store.CreateToken(ctx, u.ID, "copied", nil)
				if err != nil {
					t.Fatal(err)
				}
				return func() error {
					_, _, err := store.IssueToken(ctx, u.ID, auth.Credential{TokenID: copied.ID}, auth.NewToken{Name: "replacement"})
					return err
				}
			}},
		{name: "OAuth code from a revoked session", table: "oauth_authorization_codes",
			issue: func(ctx context.Context, t *testing.T, store *auth.Store, pool *pgxpool.Pool, u auth.User) func() error {
				login, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{IPAddress: "203.0.113.9"})
				if err != nil {
					t.Fatal(err)
				}
				var sessionID uuid.UUID
				if err := pool.QueryRow(ctx, `SELECT id FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&sessionID); err != nil {
					t.Fatal(err)
				}
				clientID, redirectURI := "race-client-"+uuid.NewString(), "https://agent.example/callback"
				if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Race', $2)`,
					clientID, []string{redirectURI}); err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256([]byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"))
				return func() error {
					_, err := store.CreateAuthorizationCode(ctx, &login.User, sessionID, clientID, redirectURI,
						[]string{string(auth.CapEntriesRead)}, base64.RawURLEncoding.EncodeToString(digest[:]))
					return err
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			u := userWithPassword(t, ctx, store)
			issue := tt.issue(ctx, t, store, pool, u)

			// The statements of a password reset, held open before commit.
			revocation, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = revocation.Rollback(ctx) }()
			if _, err := revocation.Exec(ctx, `UPDATE users SET password_changed_at = now() WHERE id = $1`, u.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := revocation.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, u.ID); err != nil {
				t.Fatal(err)
			}
			if err := auth.RevokeSignIns(ctx, revocation, u.ID); err != nil {
				t.Fatal(err)
			}

			issued := make(chan error, 1)
			go func() { issued <- issue() }()
			waitForLockWaiter(t, ctx, pool, issued)
			if err := revocation.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-issued; !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("issuance error = %v, want ErrInvalidToken", err)
			}
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+tt.table+` WHERE user_id = $1`, u.ID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%s after the revocation: %d rows, want 0", tt.table, n)
			}
		})
	}
}

// A password change that starts while a credential is being issued waits for
// the issuance to commit, then revokes what it created.
func TestRevocationWaitsForInFlightIssuance(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)

	// The statements of IssueToken, held open before commit.
	issuance, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = issuance.Rollback(ctx) }()
	if err := auth.HoldSignIns(ctx, issuance, u.ID, auth.Credential{}); err != nil {
		t.Fatal(err)
	}
	if _, err := issuance.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, access)
		VALUES ($1, $2, 'in flight', $3, 'read_write')`, uuid.New(), u.ID, []byte(uuid.NewString())); err != nil {
		t.Fatal(err)
	}

	changed := make(chan error, 1)
	go func() { changed <- store.ChangePassword(ctx, u.ID, uuid.New(), "a brand new password") }()
	waitForLockWaiter(t, ctx, pool, changed)
	if err := issuance.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-changed; err != nil {
		t.Fatalf("change password: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_tokens WHERE user_id = $1`, u.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("api_tokens issued during the change: %d rows, want 0", n)
	}
}
