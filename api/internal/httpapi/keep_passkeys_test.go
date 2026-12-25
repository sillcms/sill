package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
)

func passkeysLeft(t *testing.T, pool *pgxpool.Pool, email string) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM passkey_credentials k JOIN users u ON u.id = k.user_id WHERE u.email = $1`, email).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const changedPassword = "a new long passphrase"

func resetPassword(t *testing.T, store *auth.Store, email string) {
	t.Helper()
	token, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), token, changedPassword); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordResetKeepsThePasskeyThatSignInAsksFor(t *testing.T) {
	const needsPassword = `"detail":"your password changed: sign in with the new password first, then use your passkey"`
	for name, change := range map[string]func(*testing.T, *pgxpool.Pool, *auth.Store, string){
		"reset": func(t *testing.T, _ *pgxpool.Pool, store *auth.Store, email string) { resetPassword(t, store, email) },
		"change": func(t *testing.T, pool *pgxpool.Pool, store *auth.Store, email string) {
			var user, session uuid.UUID
			if err := pool.QueryRow(t.Context(), `SELECT u.id, s.id FROM users u JOIN admin_sessions s ON s.user_id = u.id
				WHERE u.email = $1 AND s.second_factor_state = 'verified'`, email).Scan(&user, &session); err != nil {
				t.Fatal(err)
			}
			if err := store.ChangePassword(t.Context(), user, session, sessionPassword, changedPassword); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			app, pool, store := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
			email := uuid.NewString() + "@example.test"
			personWithPassword(t, pool, email)
			session := sessionCookie(t, login(t, app, email, sessionPassword)).Value
			own, other := registerPasskeyForTest(t, app, session, "Laptop"), registerPasskeyForTest(t, app, session, "Unknown")
			putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0}`)
			resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("password before = %d %s, want 202", resp.StatusCode, body)
			}
			old := sessionCookie(t, resp)
			change(t, pool, store, email)

			if resp, body := passkeySignIn(t, app, own, `,"second_step":true`, old); resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("passkey after the old password = %d %s, want 401", resp.StatusCode, body)
			}
			if resp, body := passkeySignIn(t, app, own, ""); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, needsPassword) {
				t.Errorf("passkey alone = %d %s, want 401 that asks for the password", resp.StatusCode, body)
			}
			if resp, body := passwordSignIn(t, app, email, sessionPassword, nil); resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("old password = %d %s, want 401", resp.StatusCode, body)
			}
			var refused int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history WHERE email = $1 AND method = 'passkey' AND NOT success`, email).Scan(&refused); err != nil {
				t.Fatal(err)
			}
			if refused != 1 {
				t.Errorf("refused passkeys in the sign-in history = %d, want 1", refused)
			}
			// Single sign-on starts a sign-in too, which the passkey finishes.
			resp, body = passwordSignIn(t, app, email, changedPassword, nil)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("new password = %d %s, want 202", resp.StatusCode, body)
			}
			if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET method = 'oidc' WHERE second_factor_state = 'pending_verification'`); err != nil {
				t.Fatal(err)
			}
			if resp, body := passkeySignIn(t, app, own, `,"second_step":true`, sessionCookie(t, resp)); resp.StatusCode != http.StatusOK {
				t.Fatalf("single sign-on and passkey = %d %s, want 200", resp.StatusCode, body)
			}
			if resp, body := passkeySignIn(t, app, own, ""); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, needsPassword) {
				t.Errorf("passkey alone after single sign-on = %d %s, want 401 that asks for the password", resp.StatusCode, body)
			}
			resp, body = passwordSignIn(t, app, email, changedPassword, nil)
			if resp.StatusCode != http.StatusAccepted || !strings.Contains(body, `"method":"passkey","setup_required":false`) {
				t.Fatalf("new password alone = %d %s, want 202 that asks for the passkey", resp.StatusCode, body)
			}
			if resp, body := passkeySignIn(t, app, own, `,"second_step":true`, sessionCookie(t, resp)); resp.StatusCode != http.StatusOK {
				t.Fatalf("new password and passkey = %d %s, want 200", resp.StatusCode, body)
			}
			if resp, body := passkeySignIn(t, app, own, ""); resp.StatusCode != http.StatusOK {
				t.Errorf("the passkey alone after that = %d %s, want 200", resp.StatusCode, body)
			}
			if resp, body := passkeySignIn(t, app, other, ""); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, needsPassword) {
				t.Errorf("the passkey not used since = %d %s, want 401 that asks for the password", resp.StatusCode, body)
			}
		})
	}
}

func TestPasswordResetRemovesPasskeysThatSignInDoesNotAskFor(t *testing.T) {
	for _, tt := range []struct {
		name, policy string
		prepare      func(*testing.T, *pgxpool.Pool, uuid.UUID)
	}{
		{name: "role needs no second step"},
		{name: "days to set it up are left", policy: `{"required_roles":["editor"],"grace_days":3}`},
		{name: "the app is asked for", policy: `{"required_roles":["editor"],"grace_days":0}`,
			prepare: func(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) { addTestAuthenticator(t, pool, id, true) }},
		{name: "passkeys do not count", policy: `{"required_roles":["editor"],"grace_days":0,"allowed_methods":["totp"]}`},
		{name: "marked as cloned", policy: `{"required_roles":["editor"],"grace_days":0}`,
			prepare: func(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) {
				if _, err := pool.Exec(t.Context(), `UPDATE passkey_credentials SET clone_warning = true WHERE user_id = $1`, id); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app, pool, store := twoStepApp(t)
			email := uuid.NewString() + "@example.test"
			personWithPassword(t, pool, email)
			u, err := store.UserByEmail(t.Context(), email)
			if err != nil {
				t.Fatal(err)
			}
			addTestPasskey(t, pool, u.ID, false)
			if tt.policy != "" {
				putTwoStepPolicy(t, app, tt.policy)
			}
			if tt.prepare != nil {
				tt.prepare(t, pool, u.ID)
			}
			resetPassword(t, store, email)
			if n := passkeysLeft(t, pool, email); n != 0 {
				t.Errorf("passkeys after the reset = %d, want 0", n)
			}
		})
	}
}

// The site stopped counting passkeys while the sign-in waited, so the passkey
// didn't finish it.
func TestAKeptPasskeyThatDidNotFinishTheSignInStillNeedsThePassword(t *testing.T) {
	app, pool, store := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	key := registerPasskeyForTest(t, app, sessionCookie(t, login(t, app, email, sessionPassword)).Value, "Laptop")
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0}`)
	resetPassword(t, store, email)
	resp, body := passwordSignIn(t, app, email, changedPassword, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("new password = %d %s, want 202", resp.StatusCode, body)
	}
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"allowed_methods":["totp"]}`)
	if _, err := pool.Exec(t.Context(), `UPDATE two_factor_policy SET passkey_off_since = now() - interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	if resp, body := passkeySignIn(t, app, key, `,"second_step":true`, sessionCookie(t, resp)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("passkey that no longer counts = %d %s, want 202", resp.StatusCode, body)
	}
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"allowed_methods":["totp","passkey"]}`)
	if resp, body := passkeySignIn(t, app, key, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("passkey alone = %d %s, want 401", resp.StatusCode, body)
	}
}

// The passkey was checked just before the reset, and the sign-in it finishes
// began with the old password.
func TestAPasskeyCheckedBeforeTheResetOpensNothingAfterIt(t *testing.T) {
	app, pool, store := twoStepApp(t)
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	u, err := store.UserByEmail(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	addTestPasskey(t, pool, u.ID, false)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0}`)
	if resp, body := passwordSignIn(t, app, email, sessionPassword, nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("password = %d %s, want 202", resp.StatusCode, body)
	}
	var waiting, passkey uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT s.id, k.id FROM admin_sessions s JOIN passkey_credentials k USING (user_id) WHERE s.user_id = $1`, u.ID).Scan(&waiting, &passkey); err != nil {
		t.Fatal(err)
	}
	resetPassword(t, store, email)
	if _, err := store.CompletePasskeyLogin(t.Context(), u.ID, passkey, auth.LoginMetadata{WaitingSession: waiting}); !errors.Is(err, auth.ErrPasskeyNeedsPassword) {
		t.Errorf("finishing the sign-in = %v, want ErrPasskeyNeedsPassword", err)
	}
	var sessions int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Errorf("sessions after the reset = %d, want 0", sessions)
	}
}
