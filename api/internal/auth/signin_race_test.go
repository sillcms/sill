package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

// waitForLockWaiter returns once some connection waits on a lock or done
// has a value, whichever comes first, or after five seconds.
func waitForLockWaiter(t *testing.T, ctx context.Context, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	waitForLockWaiters(t, ctx, pool, 1, done)
}

// waitForLockWaiters returns once n connections wait on a lock or done has a
// value, whichever comes first, or after five seconds.
func waitForLockWaiters(t *testing.T, ctx context.Context, pool *pgxpool.Pool, n int, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(done) == 0 && time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= n {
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
		{name: "email change from a revoked session", table: "email_changes",
			issue: func(ctx context.Context, t *testing.T, store *auth.Store, pool *pgxpool.Pool, u auth.User) func() error {
				sessionID := signedIn(t, ctx, pool, store, u)
				store.SetEmailJobs(testdb.Jobs(t, pool))
				return func() error {
					_, err := store.RequestEmailChange(ctx, u.ID, auth.Credential{SessionID: sessionID}, "late-"+u.Email)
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
	sessionID := signedIn(t, ctx, pool, store, u)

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
	go func() { changed <- store.ChangePassword(ctx, u.ID, sessionID, testPassword, "a brand new password") }()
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

// A sign-in whose password or passkey was checked before a password reset
// committed must not insert its session after the reset deleted the others.
// The reset's statements are held open, so the sign-in reads the old password
// hash, verifies the old password and reaches its transaction mid-reset.
func TestSignInWaitsForInFlightReset(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(ctx context.Context, t *testing.T, store *auth.Store, pool *pgxpool.Pool, u auth.User) func() error
	}{
		{name: "old password",
			prepare: func(ctx context.Context, _ *testing.T, store *auth.Store, _ *pgxpool.Pool, u auth.User) func() error {
				return func() error {
					_, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{IPAddress: "203.0.113.9"})
					return err
				}
			}},
		{name: "revoked passkey",
			prepare: func(ctx context.Context, t *testing.T, store *auth.Store, pool *pgxpool.Pool, u auth.User) func() error {
				passkeyID := uuid.New()
				if _, err := pool.Exec(ctx, `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
					VALUES ($1, $2, 'example.test', $3, 'key')`, passkeyID, u.ID, []byte(uuid.NewString())); err != nil {
					t.Fatal(err)
				}
				return func() error {
					_, err := store.CompletePasskeyLogin(ctx, u.ID, passkeyID, auth.LoginMetadata{IPAddress: "203.0.113.9"})
					return err
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			u := userWithPassword(t, ctx, store)
			signIn := tt.prepare(ctx, t, store, pool, u)

			reset, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reset.Rollback(ctx) }()
			if _, err := reset.Exec(ctx, `UPDATE users SET password_hash = 'replaced', password_changed_at = now() WHERE id = $1`, u.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := reset.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, u.ID); err != nil {
				t.Fatal(err)
			}
			if err := auth.RevokeSignIns(ctx, reset, u.ID); err != nil {
				t.Fatal(err)
			}

			signedIn := make(chan error, 1)
			go func() { signedIn <- signIn() }()
			waitForLockWaiter(t, ctx, pool, signedIn)
			if err := reset.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-signedIn; !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Errorf("sign-in error = %v, want ErrInvalidCredentials", err)
			}
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("admin_sessions after the reset: %d rows, want 0", n)
			}
		})
	}
}

// A password change that starts while a reset link is being issued waits for
// the issuance, then removes the new link. The issuance is paused on a row lock
// the test holds on the earlier link, after it has taken its own locks.
func TestRevocationWaitsForResetLinkIssuance(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	sessionID := signedIn(t, ctx, pool, store, u)
	if _, _, err := store.CreateResetToken(ctx, u.Email); err != nil {
		t.Fatal(err)
	}

	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(ctx) }()
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM password_reset_tokens WHERE user_id = $1 FOR UPDATE`, u.ID); err != nil {
		t.Fatal(err)
	}

	issued := make(chan error, 1)
	go func() {
		_, _, err := store.CreateResetToken(ctx, u.Email)
		issued <- err
	}()
	waitForLockWaiters(t, ctx, pool, 1, issued)
	changed := make(chan error, 1)
	go func() { changed <- store.ChangePassword(ctx, u.ID, sessionID, testPassword, "a brand new password") }()
	waitForLockWaiters(t, ctx, pool, 2, changed)
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-issued; err != nil {
		t.Fatalf("issue reset link: %v", err)
	}
	if err := <-changed; err != nil {
		t.Fatalf("change password: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM password_reset_tokens WHERE user_id = $1`, u.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("password_reset_tokens after the change: %d rows, want 0", n)
	}
}

// A password change whose current password was checked before a reset or
// another change committed must fail and leave that change in place. The
// competing change's statements are held open, so ChangePassword reads the
// old hash, verifies the old password and reaches its transaction mid-change.
func TestChangePasswordWaitsForInFlightReset(t *testing.T) {
	tests := []struct {
		name           string
		deleteSessions bool
		want           error
	}{
		{name: "reset signs the session out", deleteSessions: true, want: auth.ErrInvalidToken},
		{name: "password replaced, session kept", want: auth.ErrInvalidCredentials},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			u := userWithPassword(t, ctx, store)
			sessionID := signedIn(t, ctx, pool, store, u)

			reset, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reset.Rollback(ctx) }()
			if _, err := reset.Exec(ctx, `UPDATE users SET password_hash = 'replaced', password_changed_at = now() WHERE id = $1`, u.ID); err != nil {
				t.Fatal(err)
			}
			if tt.deleteSessions {
				if _, err := reset.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, u.ID); err != nil {
					t.Fatal(err)
				}
			}

			changed := make(chan error, 1)
			go func() { changed <- store.ChangePassword(ctx, u.ID, sessionID, testPassword, "a brand new password") }()
			waitForLockWaiter(t, ctx, pool, changed)
			if err := reset.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-changed; !errors.Is(err, tt.want) {
				t.Errorf("change error = %v, want %v", err, tt.want)
			}
			var hash string
			if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&hash); err != nil {
				t.Fatal(err)
			}
			if hash != "replaced" {
				t.Errorf("password_hash after the change = %q, want the reset's", hash)
			}
		})
	}
}

// A password reset that reaches the account first ends the pending change: a
// confirmation that arrives during it waits and is then refused.
func TestEmailChangeConfirmationWaitsForInFlightRevocation(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	token := strings.Repeat("ab", 32)
	hash := auth.HashToken(token)
	if _, err := pool.Exec(ctx, `INSERT INTO email_changes (user_id, new_email, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 hour')`, u.ID, "new-"+u.Email, hash[:]); err != nil {
		t.Fatal(err)
	}

	revocation, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = revocation.Rollback(ctx) }()
	if _, err := revocation.Exec(ctx, `UPDATE users SET password_changed_at = now() WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan error, 1)
	go func() {
		_, err := store.ConfirmEmailChange(ctx, token)
		confirmed <- err
	}()
	waitForLockWaiter(t, ctx, pool, confirmed)
	if err := auth.RevokeSignIns(ctx, revocation, u.ID); err != nil {
		t.Fatalf("revoke while a confirmation waits: %v", err)
	}
	if err := revocation.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-confirmed; !errors.Is(err, auth.ErrInvalidEmailChangeToken) {
		t.Errorf("confirmation error = %v, want ErrInvalidEmailChangeToken", err)
	}
	var email string
	if err := pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, u.ID).Scan(&email); err != nil || email != u.Email {
		t.Errorf("email = %q, %v, want %q kept", email, err, u.Email)
	}
}

// A confirmation that reaches the account first stands: a reset through the old
// address's link that arrives during it waits and is then refused.
func TestPasswordResetWaitsForInFlightEmailConfirmation(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	reset, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("ef", 32)
	hash := auth.HashToken(token)
	if _, err := pool.Exec(ctx, `INSERT INTO email_changes (user_id, new_email, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 hour')`, u.ID, "new-"+u.Email, hash[:]); err != nil {
		t.Fatal(err)
	}

	// Holding the change's row stops the confirmation after it has locked the
	// user's row and before it commits.
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT 1 FROM email_changes WHERE user_id = $1 FOR UPDATE`, u.ID); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan error, 1)
	go func() {
		_, err := store.ConfirmEmailChange(ctx, token)
		confirmed <- err
	}()
	waitForLockWaiter(t, ctx, pool, confirmed)
	done := make(chan error, 1)
	go func() { done <- store.ResetPassword(ctx, reset, "a brand new password") }()
	waitForLockWaiters(t, ctx, pool, 2, done)
	if len(confirmed) != 0 || len(done) != 0 {
		t.Fatal("the confirmation and the reset did not overlap")
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-confirmed; err != nil {
		t.Errorf("confirmation error = %v, want none", err)
	}
	if err := <-done; !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Errorf("reset error = %v, want ErrInvalidResetToken", err)
	}
	var email string
	if err := pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, u.ID).Scan(&email); err != nil || email != "new-"+u.Email {
		t.Errorf("email = %q, %v, want the confirmed address", email, err)
	}
	if _, err := store.Login(ctx, email, testPassword, auth.LoginMetadata{IPAddress: "203.0.113.9"}); err != nil {
		t.Errorf("login with the password the refused reset left = %v", err)
	}
}

// A reset link mailed to the old address before an email change must not open
// the account afterwards, or the old mailbox keeps a way in.
func TestConfirmedEmailChangeEndsOutstandingResetLinks(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	reset, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("cd", 32)
	hash := auth.HashToken(token)
	if _, err := pool.Exec(ctx, `INSERT INTO email_changes (user_id, new_email, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 hour')`, u.ID, "new-"+u.Email, hash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConfirmEmailChange(ctx, token); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := store.ResetPassword(ctx, reset, "a brand new password"); !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Errorf("reset with the old address's link = %v, want ErrInvalidResetToken", err)
	}
	if _, _, err := store.CreateResetToken(ctx, "new-"+u.Email); err != nil {
		t.Errorf("reset link for the new address: %v", err)
	}
}

// A reset link for the old address that is being issued while the change
// commits is refused, because it would be mailed to the old address.
func TestResetLinkIssuanceWaitsForInFlightEmailChange(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	change, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = change.Rollback(ctx) }()
	if _, err := change.Exec(ctx, `UPDATE users SET email = $2 WHERE id = $1`, u.ID, "new-"+u.Email); err != nil {
		t.Fatal(err)
	}
	issued := make(chan error, 1)
	go func() {
		_, _, err := store.CreateResetToken(ctx, u.Email)
		issued <- err
	}()
	waitForLockWaiter(t, ctx, pool, issued)
	if err := change.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-issued; !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("issuance error = %v, want ErrNotFound", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM password_reset_tokens WHERE user_id = $1`, u.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("reset links after the change = %d, %v, want 0", n, err)
	}
}
