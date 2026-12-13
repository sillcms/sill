package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

// An attacker who knows a user's email can lock out only their own address:
// the user still signs in from theirs.
func TestLockoutCountsPerEmailAndClient(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 12, LockoutAttempts: 3, LockoutMinutes: 15}); err != nil {
		t.Fatalf("put policy: %v", err)
	}
	u := userWithPassword(t, ctx, store)
	attacker := auth.LoginMetadata{IPAddress: "203.0.113.9"}
	owner := auth.LoginMetadata{IPAddress: "198.51.100.7"}

	for i := range 3 {
		if _, err := store.Login(ctx, u.Email, "not the password", attacker); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("attacker failure %d: %v, want invalid credentials", i+1, err)
		}
	}
	if _, err := store.Login(ctx, u.Email, "not the password", attacker); !errors.Is(err, auth.ErrAccountLocked) {
		t.Fatalf("attacker after three failures: %v, want locked", err)
	}
	if _, err := store.Login(ctx, u.Email, testPassword, owner); err != nil {
		t.Fatalf("owner from another address during the attack: %v, want a session", err)
	}
	// The owner's success does not refill the attacker's attempts.
	if _, err := store.Login(ctx, u.Email, "not the password", attacker); !errors.Is(err, auth.ErrAccountLocked) {
		t.Fatalf("attacker after the owner signed in: %v, want still locked", err)
	}
}

func TestChangePasswordRevokesEveryOtherWayIn(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	sessionID := signedIn(t, ctx, pool, store, u)
	seedWaysIn(t, ctx, pool, store, u)

	if err := store.ChangePassword(ctx, u.ID, sessionID, testPassword, "a different long password"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	assertNoWaysIn(t, ctx, pool, u.ID)
	var sessions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE id = $1`, sessionID).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("current session after change: count %d, err %v, want kept", sessions, err)
	}
}

// A change whose current password was checked before a reset committed must
// not set its password: the reset signed the session out and replaced the
// password the change proved.
func TestChangePasswordAfterResetChangesNothing(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	sessionID := signedIn(t, ctx, pool, store, u)

	// The handler's reauthentication passes before the reset.
	ok, err := store.VerifyPassword(ctx, u.ID, testPassword, auth.LoginMetadata{})
	if err != nil || !ok {
		t.Fatalf("verify current password: ok %v, err %v", ok, err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatal(err)
	}
	const resetPassword = "the password from the reset link"
	if err := store.ResetPassword(ctx, token, resetPassword); err != nil {
		t.Fatalf("reset password: %v", err)
	}

	const changedPassword = "the password from the late change"
	err = store.ChangePassword(ctx, u.ID, sessionID, testPassword, changedPassword)
	if !errors.Is(err, auth.ErrInvalidCredentials) && !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("change after reset: %v, want invalid credentials or invalid token", err)
	}
	if _, err := store.Login(ctx, u.Email, changedPassword, auth.LoginMetadata{}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("sign in with the late change's password: %v, want invalid credentials", err)
	}
	if _, err := store.Login(ctx, u.Email, resetPassword, auth.LoginMetadata{}); err != nil {
		t.Fatalf("sign in with the reset password: %v", err)
	}
}

// Each half of the check fails on its own: a stale password with a live
// session, and a live password with a revoked session.
func TestChangePasswordRequiresCurrentPasswordAndSession(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	sessionID := signedIn(t, ctx, pool, store, u)

	if err := store.ChangePassword(ctx, u.ID, sessionID, "not the password", "a different long password"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong current password: %v, want invalid credentials", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM admin_sessions WHERE id = $1`, sessionID); err != nil {
		t.Fatal(err)
	}
	if err := store.ChangePassword(ctx, u.ID, sessionID, testPassword, "a different long password"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("revoked session: %v, want invalid token", err)
	}
	if _, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{}); err != nil {
		t.Fatalf("sign in with the unchanged password: %v", err)
	}
}

// signedIn signs u in with testPassword and returns the new session's id.
func signedIn(t *testing.T, ctx context.Context, pool *pgxpool.Pool, store *auth.Store, u auth.User) uuid.UUID {
	t.Helper()
	if _, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{}); err != nil {
		t.Fatalf("login: %v", err)
	}
	var sessionID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM admin_sessions WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, u.ID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	return sessionID
}

func TestResetPasswordRevokesEveryOtherWayIn(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	seedWaysIn(t, ctx, pool, store, u)
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(ctx, token, "a different long password"); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	assertNoWaysIn(t, ctx, pool, u.ID)
}

// seedWaysIn gives the user an unused OAuth code, a personal API token and a
// passkey: what someone who knew the old password could have left behind.
func seedWaysIn(t *testing.T, ctx context.Context, pool *pgxpool.Pool, store *auth.Store, u auth.User) {
	t.Helper()
	clientID := "change-client-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Change', $2)`,
		clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_authorization_codes (code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at)
		VALUES ($1, $2, $3, 'https://agent.example/callback', $4, 'challenge', now() + interval '5 minutes')`,
		[]byte(uuid.NewString()), clientID, u.ID, []string{string(auth.CapEntriesRead)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateToken(ctx, u.ID, "copied", nil); err != nil {
		t.Fatalf("api token: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
		VALUES ($1, $2, 'example.test', $3, 'key')`, uuid.New(), u.ID, []byte(uuid.NewString())); err != nil {
		t.Fatal(err)
	}
}

func assertNoWaysIn(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID) {
	t.Helper()
	for _, table := range []string{"oauth_authorization_codes", "api_tokens", "passkey_credentials"} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s after the password changed: %d rows, want 0", table, n)
		}
	}
}

// A zero-minute window would count no failures, so the table refuses lockout
// without one even when the API is bypassed.
func TestPolicyTableRefusesLockoutWithoutWindow(t *testing.T) {
	ctx, pool := testPool(t)
	if _, err := pool.Exec(ctx, `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 0 WHERE id`); err == nil {
		t.Fatal("lockout with a zero-minute window was stored, want a check violation")
	}
	if _, err := pool.Exec(ctx, `UPDATE password_policy SET lockout_attempts = 0, lockout_minutes = 0 WHERE id`); err != nil {
		t.Fatalf("lockout off with a zero window: %v", err)
	}
}
