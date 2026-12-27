package auth

import (
	"errors"
	"maps"
	"net/url"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/db"
)

func oidcConnectUser(t *testing.T, pool *pgxpool.Pool, store *Store, email string) (User, uuid.UUID) {
	t.Helper()
	u := userWithTestPassword(t, pool, store, email, RoleEditor)
	return u, openTestSession(t, pool, u.ID, "verified")
}

func startOIDCConnect(t *testing.T, store *Store, userID, sessionID uuid.UUID) (string, OIDCStart) {
	t.Helper()
	start, err := store.StartOIDCConnect(t.Context(), userID, sessionID)
	if err != nil {
		t.Fatalf("StartOIDCConnect: %v", err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func finishOIDCConnect(t *testing.T, p *oidctest.Provider, store *Store, state string, start OIDCStart, sessionID uuid.UUID, extra map[string]any) (OIDCConnectResult, error) {
	t.Helper()
	p.Issue(start.URL, "code-connect", extra)
	return store.FinishOIDCConnect(t.Context(), state, start.Binding, "code-connect", sessionID)
}

func TestOIDCConnectAsksForTheProviderAccount(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	_, connectStart := startOIDCConnect(t, store, u.ID, sessionID)
	connectURL, err := url.Parse(connectStart.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := connectURL.Query().Get("prompt"); got != "select_account" {
		t.Errorf("connect prompt = %q, want select_account", got)
	}

	_, signInStart := startOIDC(t, store, "/")
	signInURL, err := url.Parse(signInStart.URL)
	if err != nil {
		t.Fatal(err)
	}
	if query := signInURL.Query(); query.Has("prompt") {
		t.Errorf("sign-in prompt = %q, want none", query.Get("prompt"))
	}
	admin, err := store.CreateUser(t.Context(), "sso-admin@example.test", "SSO Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	inviteStart, err := store.StartOIDCInviteSignIn(t.Context(), copiedInvite(t, store, admin.ID, "invited@example.test"))
	if err != nil {
		t.Fatal(err)
	}
	inviteURL, err := url.Parse(inviteStart.URL)
	if err != nil {
		t.Fatal(err)
	}
	if query := inviteURL.Query(); query.Has("prompt") {
		t.Errorf("invite prompt = %q, want none", query.Get("prompt"))
	}
}

func TestOIDCConnectLeavesSelectAccountOutWhenTheProviderListsOtherValues(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	authQuery := func(store *Store) url.Values {
		t.Helper()
		_, start := startOIDCConnect(t, store, u.ID, sessionID)
		authURL, err := url.Parse(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		return authURL.Query()
	}
	if got := authQuery(store).Get("prompt"); got != "select_account" {
		t.Fatalf("connect without prompt_values_supported has prompt = %q, want select_account", got)
	}

	p.SetPromptValuesSupported("login", "consent")
	listed := NewStore(pool)
	if err := listed.ConfigureOIDC(store.oidc.cfg); err != nil {
		t.Fatal(err)
	}
	if query := authQuery(listed); query.Has("prompt") {
		t.Errorf("connect prompt = %q, want none", query.Get("prompt"))
	}
}

func TestOIDCConnectLeavesSelectAccountOutWithTheSettingOff(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	_, start := startOIDCConnect(t, store, u.ID, sessionID)
	authURL, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := authURL.Query().Get("prompt"); got != "select_account" {
		t.Fatalf("connect with the setting on has prompt = %q, want select_account", got)
	}

	cfg := store.oidc.cfg
	cfg.OmitSelectAccount = true
	off := NewStore(pool)
	if err := off.ConfigureOIDC(cfg); err != nil {
		t.Fatal(err)
	}
	_, start = startOIDCConnect(t, off, u.ID, sessionID)
	authURL, err = url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if query := authURL.Query(); query.Has("prompt") {
		t.Errorf("connect prompt = %q, want none", query.Get("prompt"))
	}
}

func TestOIDCConnectLinksAndListsOnlySafeFields(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)

	res, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("FinishOIDCConnect: %v", err)
	}
	if !res.Changed || res.User.ID != u.ID || res.Provider != "Test IdP" || res.Email != "ada@example.test" {
		t.Errorf("connect = %+v", res)
	}
	var sessions, users int
	var email, name, role string
	var managedBy *string
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM admin_sessions WHERE user_id = $1),
		(SELECT count(*) FROM users), u.email, u.name, u.role, u.email_managed_by FROM users u WHERE u.id = $1`, u.ID).
		Scan(&sessions, &users, &email, &name, &role, &managedBy); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || users != 1 || email != u.Email || name != u.Name || role != string(u.Role) || managedBy != nil {
		t.Errorf("sessions = %d, users = %d, account = %q/%q/%s, managed by %v; the connect must change none of them", sessions, users, email, name, role, managedBy)
	}
	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].ID != res.IdentityID || accounts[0].Provider != "Test IdP" || accounts[0].Email != "ada@example.test" || !accounts[0].Current {
		t.Fatalf("accounts = %+v", accounts)
	}
	var subject string
	if err := pool.QueryRow(t.Context(), `SELECT subject FROM user_identities WHERE id = $1`, res.IdentityID).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	if subject == "" {
		t.Error("the stored identity has no subject")
	}
}

func TestOIDCConnectNeedsTheStartingSessionInTheSameBrowser(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	a, sessionA := oidcConnectUser(t, pool, store, "a@example.test")
	_, sessionB := oidcConnectUser(t, pool, store, "b@example.test")
	state, start := startOIDCConnect(t, store, a.ID, sessionA)

	_, err := finishOIDCConnect(t, p, store, state, start, sessionB, nil)
	if got := refusalReason(err); got != OIDCRefusedConnectSession {
		t.Fatalf("another browser's session: refusal = %q (err %v), want %q", got, err, OIDCRefusedConnectSession)
	}
	var linked int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_identities`).Scan(&linked); err != nil {
		t.Fatal(err)
	}
	if linked != 0 {
		t.Errorf("linked identities = %d, want 0", linked)
	}
}

func TestOIDCConnectRefusesAnEndedSession(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	if err := store.DeleteSession(t.Context(), sessionID); err != nil {
		t.Fatal(err)
	}
	_, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if got := refusalReason(err); got != OIDCRefusedConnectSession {
		t.Fatalf("ended session: refusal = %q (err %v), want %q", got, err, OIDCRefusedConnectSession)
	}
}

func TestOIDCConnectStateIsSingleUse(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	if _, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil); err != nil {
		t.Fatalf("first finish: %v", err)
	}
	p.Issue(start.URL, "code-replay", nil)
	if _, err := store.FinishOIDCConnect(t.Context(), state, start.Binding, "code-replay", sessionID); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("replay err = %v, want ErrOIDCState", err)
	}
}

func TestOIDCConnectAndSignInStatesDoNotInterchange(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")

	signInState, signInStart := startOIDC(t, store, "/")
	p.Issue(signInStart.URL, "code-signin", nil)
	if _, err := store.FinishOIDCConnect(t.Context(), signInState, signInStart.Binding, "code-signin", sessionID); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("sign-in state as connect err = %v, want ErrOIDCState", err)
	}

	connectState, connectStart := startOIDCConnect(t, store, u.ID, sessionID)
	p.Issue(connectStart.URL, "code-connect", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), connectState, connectStart.Binding, "code-connect", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("connect state as sign-in err = %v, want ErrOIDCState", err)
	}
	var identities, sessions int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_identities), (SELECT count(*) FROM admin_sessions WHERE user_id = $1)`, u.ID).Scan(&identities, &sessions); err != nil {
		t.Fatal(err)
	}
	if identities != 0 || sessions != 1 {
		t.Errorf("identities = %d, sessions = %d; want 0 and the original session", identities, sessions)
	}
}

func TestOIDCConnectRefusals(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{AllowedDomains: []string{"example.test"}})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	other, _ := oidcConnectUser(t, pool, store, "other@example.test")
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
		VALUES ($1, $2, $3, 'subject-1', 'ada@example.test')`, uuid.New(), other.ID, p.URL()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{"account of another user", nil, OIDCRefusedAlreadyConnected},
		{"unverified email", map[string]any{"sub": "unverified", "email_verified": false}, OIDCRefusedUnverifiedEmail},
		{"domain not allowed", map[string]any{"sub": "other-domain", "email": "ada@elsewhere.example"}, OIDCRefusedDomain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, start := startOIDCConnect(t, store, u.ID, sessionID)
			_, err := finishOIDCConnect(t, p, store, state, start, sessionID, tc.extra)
			if got := refusalReason(err); got != tc.want {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, tc.want)
			}
		})
	}
}

func TestOIDCConnectAllowsOnlyOneAccountOfAProvider(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	secondState, secondStart := startOIDCConnect(t, store, u.ID, sessionID)
	thirdState, thirdStart := startOIDCConnect(t, store, u.ID, sessionID)
	first, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := store.StartOIDCConnect(t.Context(), u.ID, sessionID); !errors.Is(err, ErrOIDCProviderConnected) {
		t.Fatalf("second start err = %v, want ErrOIDCProviderConnected", err)
	}

	p.Issue(thirdStart.URL, "code-connect-other", map[string]any{"sub": "subject-2"})
	_, err = store.FinishOIDCConnect(t.Context(), thirdState, thirdStart.Binding, "code-connect-other", sessionID)
	if got := refusalReason(err); got != OIDCRefusedProviderConnected {
		t.Fatalf("second account refusal = %q (err %v), want %q", got, err, OIDCRefusedProviderConnected)
	}

	p.Issue(secondStart.URL, "code-connect-again", map[string]any{"email": "ada.new@example.test"})
	again, err := store.FinishOIDCConnect(t.Context(), secondState, secondStart.Binding, "code-connect-again", sessionID)
	if err != nil {
		t.Fatalf("connecting the same account again: %v", err)
	}
	if again.Changed || again.IdentityID != first.IdentityID || again.Email != "ada@example.test" {
		t.Errorf("same account again = %+v, want unchanged identity %s with the stored email", again, first.IdentityID)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_identities WHERE user_id = $1`, u.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("identities = %d, want 1", count)
	}
	var storedEmail string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM user_identities WHERE id = $1`, first.IdentityID).Scan(&storedEmail); err != nil {
		t.Fatal(err)
	}
	if storedEmail != "ada@example.test" {
		t.Errorf("stored email after connecting again = %q, want ada@example.test", storedEmail)
	}
}

func TestOIDCConnectRefusesAViewAsSession(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	admin, sessionID := oidcConnectUser(t, pool, store, "admin@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE id = $1`, admin.ID); err != nil {
		t.Fatal(err)
	}
	admin.Role = RoleAdministrator
	target := userWithTestPassword(t, pool, store, "target@example.test", RoleEditor)
	state, start := startOIDCConnect(t, store, admin.ID, sessionID)
	if _, err := store.StartImpersonation(t.Context(), &admin, sessionID, target.ID, "check"); err != nil {
		t.Fatal(err)
	}
	_, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if got := refusalReason(err); got != OIDCRefusedConnectSession {
		t.Fatalf("view-as refusal = %q (err %v), want %q", got, err, OIDCRefusedConnectSession)
	}
}

func TestDisconnectConnectedAccount(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	connected, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET email_managed_by = 'Test IdP' WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_identities SET manages_email = true WHERE id = $1`, connected.IdentityID); err != nil {
		t.Fatal(err)
	}
	otherOIDC := openTestSession(t, pool, u.ID, "verified")
	passwordSession := openTestSession(t, pool, u.ID, "verified")
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET method = 'oidc' WHERE id = $1`, otherOIDC); err != nil {
		t.Fatal(err)
	}

	disconnected, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID)
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if disconnected.Email != "ada@example.test" || disconnected.Provider != "Test IdP" {
		t.Errorf("disconnected = %+v", disconnected)
	}
	var identities, oidcSessions, passwordSessions, currentSessions int
	var managedBy *string
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_identities WHERE id = $1),
		(SELECT count(*) FROM admin_sessions WHERE id = $2), (SELECT count(*) FROM admin_sessions WHERE id = $3),
		(SELECT count(*) FROM admin_sessions WHERE id = $4), (SELECT email_managed_by FROM users WHERE id = $5)`, connected.IdentityID, otherOIDC, passwordSession, sessionID, u.ID).
		Scan(&identities, &oidcSessions, &passwordSessions, &currentSessions, &managedBy); err != nil {
		t.Fatal(err)
	}
	if identities != 0 || oidcSessions != 0 || passwordSessions != 1 || currentSessions != 1 || managedBy != nil {
		t.Errorf("identities = %d, oidc session rows = %d, password session rows = %d, current session rows = %d, managed by = %v", identities, oidcSessions, passwordSessions, currentSessions, managedBy)
	}
}

// A second step replaces the recorded method, so a session that single sign-on
// started and a code finished has to end too.
func TestDisconnectEndsTheSessionsSingleSignOnMayHaveStarted(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	configureTestTwoFactor(t, store)
	u, enrollment := enrolledUser(t, pool, store, "owner@example.test", RoleEditor)
	keep := openTestSession(t, pool, u.ID, "verified")
	state, start := startOIDCConnect(t, store, u.ID, keep)
	connected, err := finishOIDCConnect(t, p, store, state, start, keep, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	state, start = startOIDC(t, store, "")
	p.Issue(start.URL, "code-sign-in", nil)
	pending, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-sign-in", LoginMetadata{})
	if err != nil || pending.SecondFactor != SecondFactorVerification {
		t.Fatalf("single sign-on = %+v, %v; want it to wait for a code", pending.LoginResult, err)
	}
	other, err := store.CompleteTwoFactorLogin(t.Context(), pending.SessionToken, nextCode(t, enrollmentSecret(t, enrollment)), false, LoginMetadata{})
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	ends := map[string]bool{"": true, "password": false, "totp": true, "recovery_code": true, "passkey": true, "oidc": true, "trusted_browser": true}
	sessions := map[string]uuid.UUID{}
	for method := range ends {
		sessions[method] = openTestSession(t, pool, u.ID, "verified")
		if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET method = $2 WHERE id = $1`, sessions[method], method); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET method = 'totp' WHERE id = $1`, keep); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET second_step_at = now() WHERE id = $1`, sessions["password"]); err != nil {
		t.Fatal(err)
	}
	trustHash := HashToken(testToken(uuid.New()))
	if _, err := pool.Exec(t.Context(), `INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '30 days')`, uuid.New(), u.ID, trustHash[:]); err != nil {
		t.Fatal(err)
	}

	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, keep); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if _, _, err := store.ResolveSession(t.Context(), other.SessionToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the session of single sign-on and a code after the disconnect = %v, want ErrInvalidToken", err)
	}
	open := func(id uuid.UUID) (found bool) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM admin_sessions WHERE id = $1)`, id).Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	for method, end := range ends {
		if open(sessions[method]) == end {
			t.Errorf("session with method %q ended = %v, want %v", method, !end, end)
		}
	}
	if !open(keep) {
		t.Error("the present session ended")
	}
	var proofEnded bool
	if err := pool.QueryRow(t.Context(), `SELECT second_step_at IS NULL FROM admin_sessions WHERE id = $1`, sessions["password"]).Scan(&proofEnded); err != nil {
		t.Fatal(err)
	}
	if !proofEnded {
		t.Error("the password session kept its second-step proof")
	}
	var trustedBrowsers int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM trusted_browsers WHERE user_id = $1`, u.ID).Scan(&trustedBrowsers); err != nil {
		t.Fatal(err)
	}
	if trustedBrowsers != 0 {
		t.Errorf("trusted browsers left = %d, want 0", trustedBrowsers)
	}
}

// One account came with the user's email, another was connected by hand. Only
// disconnecting the first gives the email back, whatever the providers are
// called now.
func TestDisconnectReturnsTheEmailToSill(t *testing.T) {
	for _, tc := range []struct {
		name         string
		configured   string // the provider's name now, or "" for none
		managedBy    string
		formerOwns   bool // the former provider's account came with the email
		removeFormer bool
		want         string
	}{
		{name: "provider turned off", managedBy: "Test IdP"},
		{name: "provider renamed", configured: "New name", managedBy: "Test IdP"},
		{name: "renamed provider stays", configured: "New name", managedBy: "Test IdP", removeFormer: true, want: "Test IdP"},
		{name: "former provider", configured: "Test IdP", managedBy: "Old IdP", formerOwns: true, removeFormer: true},
		{name: "former provider of the same name", configured: "Test IdP", managedBy: "Test IdP", formerOwns: true, removeFormer: true},
		{name: "former provider stays", configured: "Test IdP", managedBy: "Test IdP", formerOwns: true, want: "Test IdP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := oidctest.New(t)
			store, pool := oidcTestStore(t, p, OIDCPolicy{})
			u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
			state, start := startOIDCConnect(t, store, u.ID, sessionID)
			connected, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			former := uuid.New()
			if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
				VALUES ($1, $2, 'https://old-provider.example.test', 'subject-old', 'ada@example.test')`, former, u.ID); err != nil {
				t.Fatal(err)
			}
			owner, remove := connected.IdentityID, connected.IdentityID
			if tc.formerOwns {
				owner = former
			}
			if tc.removeFormer {
				remove = former
			}
			if _, err := pool.Exec(t.Context(), `UPDATE user_identities SET manages_email = true WHERE id = $1`, owner); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `UPDATE users SET email_managed_by = $2 WHERE id = $1`, u.ID, tc.managedBy); err != nil {
				t.Fatal(err)
			}
			now := NewStore(pool)
			if tc.configured != "" {
				cfg := store.oidc.cfg
				cfg.Name = tc.configured
				if err := now.ConfigureOIDC(cfg); err != nil {
					t.Fatal(err)
				}
			}

			accounts, err := now.ListConnectedAccounts(t.Context(), u.ID)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			current := map[uuid.UUID]bool{}
			for _, a := range accounts {
				current[a.ID] = a.Current
			}
			if want := map[uuid.UUID]bool{connected.IdentityID: tc.configured != "", former: false}; !maps.Equal(current, want) {
				t.Errorf("listed accounts and whether they are current = %v, want %v", current, want)
			}
			if _, err := now.DisconnectConnectedAccount(t.Context(), u.ID, remove, sessionID); err != nil {
				t.Fatalf("disconnect: %v", err)
			}
			var managedBy string
			if err := pool.QueryRow(t.Context(), `SELECT coalesce(email_managed_by, '') FROM users WHERE id = $1`, u.ID).Scan(&managedBy); err != nil {
				t.Fatal(err)
			}
			if managedBy != tc.want {
				t.Errorf("email managed by %q, want %q", managedBy, tc.want)
			}
		})
	}
}

// A sign-in that links an account by email makes it the only owner; connecting
// by hand does not.
func TestLinkedAccountOwnsTheEmail(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{LinkVerifiedEmail: true})
	u := userWithTestPassword(t, pool, store, "ada@example.test", RoleEditor)
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email, manages_email)
		VALUES (gen_random_uuid(), $1, 'https://old-provider.example.test', 'subject-old', 'ada@example.test', true)`, u.ID); err != nil {
		t.Fatal(err)
	}
	owner := func() (issuer string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(issuer, ' '), '') FROM user_identities WHERE user_id = $1 AND manages_email`, u.ID).Scan(&issuer); err != nil {
			t.Fatal(err)
		}
		return issuer
	}
	state, start := startOIDC(t, store, "")
	p.Issue(start.URL, "code-link", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-link", LoginMetadata{}); err != nil {
		t.Fatalf("sign in: %v", err)
	}
	if got := owner(); got != p.URL() {
		t.Errorf("the email came with the account of %q, want %q", got, p.URL())
	}

	if _, err := pool.Exec(t.Context(), `DELETE FROM user_identities WHERE user_id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	sessionID := openTestSession(t, pool, u.ID, "verified")
	state, start = startOIDCConnect(t, store, u.ID, sessionID)
	if _, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if got := owner(); got != "" {
		t.Errorf("connecting by hand made the account of %q own the email", got)
	}
}

func TestDisconnectEndsTrustOnlyWhenItSucceeds(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	connected, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	trustedSession := openTestSession(t, pool, u.ID, "verified")
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET method = 'trusted_browser' WHERE id = $1`, trustedSession); err != nil {
		t.Fatal(err)
	}
	trustHash := HashToken(testToken(uuid.New()))
	if _, err := pool.Exec(t.Context(), `INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '30 days')`, uuid.New(), u.ID, trustHash[:]); err != nil {
		t.Fatal(err)
	}
	left := func() (sessions, browsers int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM admin_sessions WHERE id = $1),
			(SELECT count(*) FROM trusted_browsers WHERE user_id = $2)`, trustedSession, u.ID).Scan(&sessions, &browsers); err != nil {
			t.Fatal(err)
		}
		return sessions, browsers
	}

	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, uuid.New(), sessionID); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("unknown id err = %v, want not found", err)
	}
	if sessions, browsers := left(); sessions != 1 || browsers != 1 {
		t.Fatalf("unknown id left sessions = %d, trusted browsers = %d; want one of each", sessions, browsers)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_hash = NULL WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID); !errors.Is(err, ErrLastSignInWay) {
		t.Fatalf("last way in err = %v, want ErrLastSignInWay", err)
	}
	if sessions, browsers := left(); sessions != 1 || browsers != 1 {
		t.Fatalf("last-way refusal left sessions = %d, trusted browsers = %d; want one of each", sessions, browsers)
	}

	setTestPassword(t, pool, u.ID)
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if sessions, browsers := left(); sessions != 0 || browsers != 0 {
		t.Errorf("disconnect left trusted-browser sessions = %d, trusted browsers = %d; want none", sessions, browsers)
	}
}

func TestDisconnectConnectedAccountRefusals(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	other, _ := oidcConnectUser(t, pool, store, "other@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	connected, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), other.ID, connected.IdentityID, uuid.Nil); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("somebody else's id err = %v, want not found", err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, uuid.New(), sessionID); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("unknown id err = %v, want not found", err)
	}

	// With neither a password nor a passkey left, the account is the only way in.
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_hash = NULL WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID); !errors.Is(err, ErrLastSignInWay) {
		t.Fatalf("last way in err = %v, want ErrLastSignInWay", err)
	}
	var stillThere bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM user_identities WHERE id = $1)`, connected.IdentityID).Scan(&stillThere); err != nil {
		t.Fatal(err)
	}
	if !stillThere {
		t.Error("the refused disconnect removed the identity")
	}
}

func TestConcurrentPasskeyAndOIDCRemovalsCannotRemoveBothWaysIn(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	if err := store.ConfigurePasskeys("localhost", []string{"http://localhost"}); err != nil {
		t.Fatal(err)
	}
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	state, start := startOIDCConnect(t, store, u.ID, sessionID)
	connected, err := finishOIDCConnect(t, p, store, state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	passkeyID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
		VALUES ($1, $2, 'localhost', $3, 'key')`, passkeyID, u.ID, []byte(uuid.NewString())); err != nil {
		t.Fatal(err)
	}
	// The password is gone: passkey and provider account are the only ways in.
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_hash = NULL WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, remove := range []func() error{
		func() error { return store.DeletePasskey(t.Context(), u.ID, passkeyID, sessionID) },
		func() error {
			_, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID)
			return err
		},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- remove()
		}()
	}
	wg.Wait()
	close(errs)
	var successes, conflicts int
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrLastSignInWay):
			conflicts++
		default:
			t.Errorf("removal err = %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes = %d, conflicts = %d; want one of each", successes, conflicts)
	}
	var ways int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_identities WHERE user_id = $1) +
		(SELECT count(*) FROM passkey_credentials WHERE user_id = $1)`, u.ID).Scan(&ways); err != nil {
		t.Fatal(err)
	}
	if ways != 1 {
		t.Errorf("ways in left = %d, want exactly 1", ways)
	}
}
