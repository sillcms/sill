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
	if _, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{}); err != nil {
		t.Fatalf("login: %v", err)
	}
	var sessionID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	seedWaysIn(t, ctx, pool, store, u)

	if err := store.ChangePassword(ctx, u.ID, sessionID, "a different long password"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	assertNoWaysIn(t, ctx, pool, u.ID)
	var sessions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE id = $1`, sessionID).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("current session after change: count %d, err %v, want kept", sessions, err)
	}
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
