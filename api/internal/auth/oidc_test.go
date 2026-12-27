package auth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/testdb"
)

// FinishOIDCSignIn finishes a state of the sign-in flow only; the server uses
// FinishOIDCCallback, which finishes both.
func (s *Store) FinishOIDCSignIn(ctx context.Context, state, binding, code string, meta LoginMetadata) (OIDCResult, error) {
	_, st, id, err := s.finishOIDCState(ctx, OIDCMainProviderKey, state, binding, code)
	if err != nil {
		return OIDCResult{}, err
	}
	if st.connectUserID != nil {
		return OIDCResult{}, ErrOIDCState
	}
	return s.finishOIDCSignIn(ctx, s.oidc, st, id, meta)
}

// FinishOIDCConnect finishes a state of the connect flow only.
func (s *Store) FinishOIDCConnect(ctx context.Context, state, binding, code string, currentSessionID uuid.UUID) (OIDCConnectResult, error) {
	o, st, id, err := s.finishOIDCState(ctx, OIDCMainProviderKey, state, binding, code)
	if err != nil {
		return OIDCConnectResult{}, err
	}
	if st.connectUserID == nil || st.connectSessionID == nil {
		return OIDCConnectResult{}, ErrOIDCState
	}
	return s.connectOIDCIdentity(ctx, o, id, st.returnTo, *st.connectUserID, *st.connectSessionID, currentSessionID)
}

func oidcTestStore(t *testing.T, p *oidctest.Provider, policy OIDCPolicy) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureOIDC(OIDCConfig{
		Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
		CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
		AdminURL:    "https://admin.example.test", ReturnOrigins: []string{"https://site.example.test"},
	}); err != nil {
		t.Fatal(err)
	}
	if policy.DefaultRole == "" {
		policy.DefaultRole = RoleContributor
	}
	if _, err := store.PutOIDCPolicy(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	return store, pool
}

func startOIDC(t *testing.T, s *Store, returnTo string) (state string, start OIDCStart) {
	t.Helper()
	start, err := s.StartOIDCSignIn(t.Context(), returnTo, false)
	if err != nil {
		t.Fatalf("StartOIDCSignIn: %v", err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func refusalReason(err error) string {
	if r, ok := errors.AsType[*OIDCRefusal](err); ok {
		return r.Reason
	}
	return ""
}

func TestOIDCSignInCreatesUserAndSession(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleAuthor, AllowedDomains: []string{"example.test"}})
	state, start := startOIDC(t, store, "/entries?type=post")
	p.Issue(start.URL, "code-1", nil)

	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{IPAddress: "192.0.2.1"})
	if err != nil {
		t.Fatalf("FinishOIDCSignIn: %v", err)
	}
	if res.ReturnTo != "https://admin.example.test/entries?type=post" {
		t.Errorf("ReturnTo = %q", res.ReturnTo)
	}
	if res.User.Email != "ada@example.test" || res.User.Role != RoleAuthor || res.User.Name != "Ada" {
		t.Errorf("user = %+v, want ada@example.test as author named Ada", res.User)
	}
	if res.SecondFactor != "" {
		t.Errorf("SecondFactor = %q, want none", res.SecondFactor)
	}
	if _, _, err := store.ResolveSession(t.Context(), res.SessionToken); err != nil {
		t.Errorf("ResolveSession: %v", err)
	}
	var managedBy *string
	var hasPassword, owns bool
	if err := pool.QueryRow(t.Context(), `SELECT email_managed_by, password_hash IS NOT NULL,
		EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id AND i.manages_email) FROM users u WHERE id = $1`,
		res.User.ID).Scan(&managedBy, &hasPassword, &owns); err != nil {
		t.Fatal(err)
	}
	if managedBy == nil || *managedBy != "Test IdP" || hasPassword || !owns {
		t.Errorf("email_managed_by = %v, password set = %v, account owns the email = %v; want Test IdP, no password and true", managedBy, hasPassword, owns)
	}
	var method, providerKey string
	if err := pool.QueryRow(t.Context(), `SELECT method, provider_key FROM login_history WHERE user_id = $1 AND success`, res.User.ID).Scan(&method, &providerKey); err != nil || method != "oidc" || providerKey != OIDCMainProviderKey {
		t.Errorf("login history method/provider = %q/%q, %v; want oidc/main", method, providerKey, err)
	}

	// The same identity signs in again to the same account.
	state, start = startOIDC(t, store, "")
	p.Issue(start.URL, "code-2", nil)
	again, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{})
	if err != nil || again.User.ID != res.User.ID {
		t.Fatalf("second sign-in = %v, %v; want user %s", again.User.ID, err, res.User.ID)
	}
	if again.ReturnTo != "https://admin.example.test/" {
		t.Errorf("default ReturnTo = %q", again.ReturnTo)
	}
}

func TestOIDCLoginHistoryKeepsTheProviderNameOfEachSignIn(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})

	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)
	first, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{})
	if err != nil {
		t.Fatalf("first sign-in: %v", err)
	}
	var firstID uuid.UUID
	var key, name string
	if err := pool.QueryRow(t.Context(), `SELECT id, provider_key, provider_name FROM login_history
		WHERE user_id = $1 AND method = 'oidc' AND success`, first.User.ID).Scan(&firstID, &key, &name); err != nil {
		t.Fatal(err)
	}
	if key != OIDCMainProviderKey || name != "Test IdP" {
		t.Fatalf("first sign-in provider = %q/%q, want main/Test IdP", key, name)
	}

	if err := store.ConfigureOIDC(OIDCConfig{
		Name: "Renamed IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
		CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
		AdminURL:    "https://admin.example.test", ReturnOrigins: []string{"https://site.example.test"},
	}); err != nil {
		t.Fatal(err)
	}
	state, start = startOIDC(t, store, "/")
	p.Issue(start.URL, "code-2", nil)
	second, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{})
	if err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
	if first.User.ID != second.User.ID {
		t.Fatalf("sign-ins used users %s and %s, want one account", first.User.ID, second.User.ID)
	}

	rows, err := pool.Query(t.Context(), `SELECT id, provider_key, provider_name FROM login_history
		WHERE user_id = $1 AND method = 'oidc' AND success`, first.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	type historyProvider struct {
		id        uuid.UUID
		key, name string
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (historyProvider, error) {
		var out historyProvider
		err := r.Scan(&out.id, &out.key, &out.name)
		return out, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("oidc history has %d rows, want 2", len(got))
	}
	for _, row := range got {
		wantName := "Renamed IdP"
		if row.id == firstID {
			wantName = "Test IdP"
		}
		if row.key != OIDCMainProviderKey || row.name != wantName {
			t.Errorf("oidc history row %s provider = %q/%q, want main/%s", row.id, row.key, row.name, wantName)
		}
	}
}

func TestOIDCStateIsSingleUseAndBrowserBound(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{})
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)

	// Another browser holds the state but not the binding cookie: refused,
	// and the state stays usable for the browser that started it.
	if _, err := store.FinishOIDCSignIn(t.Context(), state, strings.Repeat("0", 64), "code-1", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("wrong browser err = %v, want ErrOIDCState", err)
	}
	if _, err := store.FinishOIDCSignIn(t.Context(), state, "", "code-1", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("missing cookie err = %v, want ErrOIDCState", err)
	}
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{}); err != nil {
		t.Fatalf("owner after stranger: %v", err)
	}
	p.Issue(start.URL, "code-2", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("replay err = %v, want ErrOIDCState", err)
	}
}

func TestOIDCExpiredStateIsRefused(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)
	hash := HashToken(state)
	if _, err := pool.Exec(t.Context(), `UPDATE oidc_sign_in_states SET expires_at = now() - interval '1 second' WHERE state_hash = $1`, hash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("err = %v, want ErrOIDCState", err)
	}
}

func TestOIDCTokenChecks(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	for _, tc := range []struct {
		name  string
		extra map[string]any
	}{
		{"bad nonce", map[string]any{"nonce": "not-the-nonce"}},
		{"missing nonce", map[string]any{"nonce": nil}},
		{"wrong audience", map[string]any{"aud": "another-client"}},
		{"wrong issuer", map[string]any{"iss": "https://evil.example.test"}},
		{"expired", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}},
		{"missing subject", map[string]any{"sub": nil}},
		{"empty subject", map[string]any{"sub": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, start := startOIDC(t, store, "/")
			p.Issue(start.URL, "code", tc.extra)
			if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{}); !errors.Is(err, ErrOIDCToken) {
				t.Fatalf("err = %v, want ErrOIDCToken", err)
			}
		})
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users = %d, %v; want none created", users, err)
	}
}

func TestOIDCPolicyRefusals(t *testing.T) {
	p := oidctest.New(t)
	for _, tc := range []struct {
		name     string
		policy   OIDCPolicy
		existing bool
		extra    map[string]any
		want     string
	}{
		{"unverified email", OIDCPolicy{}, false, map[string]any{"email_verified": false}, OIDCRefusedUnverifiedEmail},
		{"unverified email as string", OIDCPolicy{}, false, map[string]any{"email_verified": "false"}, OIDCRefusedUnverifiedEmail},
		{"no email", OIDCPolicy{}, false, map[string]any{"email": nil}, OIDCRefusedUnverifiedEmail},
		{"disallowed domain", OIDCPolicy{AllowedDomains: []string{"corp.example.test"}}, false, nil, OIDCRefusedDomain},
		{"invite only", OIDCPolicy{InviteOnly: true}, false, nil, OIDCRefusedNotInvited},
		{"existing account not linked", OIDCPolicy{}, true, nil, OIDCRefusedNotLinked},
		{"unverified email for existing account", OIDCPolicy{LinkVerifiedEmail: true}, true, map[string]any{"email_verified": false}, OIDCRefusedUnverifiedEmail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool := oidcTestStore(t, p, tc.policy)
			if tc.existing {
				if _, err := store.CreateUser(t.Context(), "ada@example.test", "Ada", RoleEditor); err != nil {
					t.Fatal(err)
				}
			}
			state, start := startOIDC(t, store, "/")
			p.Issue(start.URL, "code", tc.extra)
			_, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{})
			if got := refusalReason(err); got != tc.want {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, tc.want)
			}
			var users, identities, sessions int
			if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM user_identities),
				(SELECT count(*) FROM admin_sessions)`).Scan(&users, &identities, &sessions); err != nil {
				t.Fatal(err)
			}
			wantUsers := 0
			if tc.existing {
				wantUsers = 1
			}
			if users != wantUsers || identities != 0 || sessions != 0 {
				t.Fatalf("users, identities, sessions = %d, %d, %d; want %d, 0, 0", users, identities, sessions, wantUsers)
			}
		})
	}
}

func TestOIDCLinksExistingAccountWhenTrusted(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{InviteOnly: true, LinkVerifiedEmail: true})
	u, err := store.CreateUser(t.Context(), "Ada@Example.test", "Ada Lovelace", RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	state, start := startOIDC(t, store, "https://site.example.test/preview")
	p.Issue(start.URL, "code", map[string]any{"email": "ADA@example.test", "email_verified": "true"})
	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{})
	if err != nil {
		t.Fatalf("FinishOIDCSignIn: %v", err)
	}
	if res.User.ID != u.ID || res.User.Role != RoleEditor {
		t.Fatalf("signed in as %+v, want existing editor %s", res.User, u.ID)
	}
	if res.ReturnTo != "https://site.example.test/preview" {
		t.Errorf("ReturnTo = %q", res.ReturnTo)
	}
	var managedBy *string
	if err := pool.QueryRow(t.Context(), `SELECT email_managed_by FROM users WHERE id = $1`, u.ID).Scan(&managedBy); err != nil {
		t.Fatal(err)
	}
	if managedBy == nil || *managedBy != "Test IdP" {
		t.Errorf("email_managed_by = %v, want Test IdP", managedBy)
	}
}

func TestOIDCSignInKeepsTwoFactorAndLockout(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{LinkVerifiedEmail: true})
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "ada@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteTwoFactorEnrollment(t.Context(), u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, enrollmentSecret(t, enrollment))); err != nil {
		t.Fatal(err)
	}
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)
	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{})
	if err != nil {
		t.Fatalf("FinishOIDCSignIn: %v", err)
	}
	if res.SecondFactor != SecondFactorVerification {
		t.Fatalf("SecondFactor = %q, want verification", res.SecondFactor)
	}
	if _, _, err := store.ResolveSession(t.Context(), res.SessionToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("pending session authenticated: %v", err)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 15`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := store.Login(t.Context(), "ada@example.test", "wrong password", LoginMetadata{IPAddress: "192.0.2.9"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("wrong password err = %v", err)
		}
	}
	state, start = startOIDC(t, store, "/")
	p.Issue(start.URL, "code-2", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{IPAddress: "192.0.2.9"}); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("locked err = %v, want ErrAccountLocked", err)
	}
}

func TestOIDCReturnTargets(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{})
	for _, target := range []string{
		"//evil.example.test/",
		"/\\evil.example.test",
		"/ok\\..",
		"https://evil.example.test/",
		"javascript:alert(1)",
		"https://user@admin.example.test/",
		"ftp://admin.example.test/",
		"entries",
		"/line\nbreak",
	} {
		t.Run(target, func(t *testing.T) {
			_, err := store.StartOIDCSignIn(t.Context(), target, false)
			var ve ValidationError
			if !errors.As(err, &ve) || ve.Field != "redirect" {
				t.Fatalf("err = %v, want redirect ValidationError", err)
			}
		})
	}
	for _, target := range []string{"/", "/entries", "https://admin.example.test/media", "https://site.example.test/"} {
		if _, err := store.StartOIDCSignIn(t.Context(), target, false); err != nil {
			t.Errorf("StartOIDCSignIn(%q) = %v", target, err)
		}
	}
}

func TestPutOIDCPolicyValidates(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	if _, err := store.PutOIDCPolicy(t.Context(), OIDCPolicy{DefaultRole: RoleAdministrator}); err == nil {
		t.Error("administrator default role accepted")
	}
	if _, err := store.PutOIDCPolicy(t.Context(), OIDCPolicy{DefaultRole: RoleEditor, AllowedDomains: []string{"not a domain"}}); err == nil {
		t.Error("invalid domain accepted")
	}
	got, err := store.PutOIDCPolicy(t.Context(), OIDCPolicy{DefaultRole: RoleEditor, AllowedDomains: []string{" @Example.COM", "example.com", ""}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.AllowedDomains) != 1 || got.AllowedDomains[0] != "example.com" {
		t.Errorf("AllowedDomains = %v, want [example.com]", got.AllowedDomains)
	}
}

// oidcCounts returns the number of users, identities, sessions and accounts
// marked as managed by a provider.
func oidcCounts(t *testing.T, pool *pgxpool.Pool) (users, identities, sessions, managed int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM user_identities),
		(SELECT count(*) FROM admin_sessions), (SELECT count(*) FROM users WHERE email_managed_by IS NOT NULL)`).
		Scan(&users, &identities, &sessions, &managed); err != nil {
		t.Fatal(err)
	}
	return users, identities, sessions, managed
}

func TestOIDCRefusalLeavesNothingBehind(t *testing.T) {
	p := oidctest.New(t)
	for _, tc := range []struct {
		name        string
		policy      OIDCPolicy
		existing    bool
		deactivate  bool
		requireRole Role
		want        string
	}{
		{"new account in a role that requires two-step setup", OIDCPolicy{}, false, false, RoleContributor, OIDCRefusedTwoFactorSetup},
		{"linked account in a role that requires two-step setup", OIDCPolicy{LinkVerifiedEmail: true}, true, false, RoleEditor, OIDCRefusedTwoFactorSetup},
		{"deactivated account", OIDCPolicy{LinkVerifiedEmail: true}, true, true, "", OIDCRefusedAccountUnusable},
		{"deactivated account in a role that requires two-step setup", OIDCPolicy{LinkVerifiedEmail: true}, true, true, RoleEditor, OIDCRefusedAccountUnusable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool := oidcTestStore(t, p, tc.policy)
			configureTestTwoFactor(t, store)
			if tc.requireRole != "" {
				if _, err := pool.Exec(t.Context(), `UPDATE two_factor_policy SET required_roles = $1`, []string{string(tc.requireRole)}); err != nil {
					t.Fatal(err)
				}
			}
			wantUsers := 0
			if tc.existing {
				wantUsers = 1
				u, err := store.CreateUser(t.Context(), "ada@example.test", "Ada", RoleEditor)
				if err != nil {
					t.Fatal(err)
				}
				if tc.deactivate {
					if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, u.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			state, start := startOIDC(t, store, "/")
			p.Issue(start.URL, "code", nil)
			_, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{})
			if got := refusalReason(err); got != tc.want {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, tc.want)
			}
			users, identities, sessions, managed := oidcCounts(t, pool)
			if users != wantUsers || identities != 0 || sessions != 0 || managed != 0 {
				t.Fatalf("users, identities, sessions, managed = %d, %d, %d, %d; want %d, 0, 0, 0",
					users, identities, sessions, managed, wantUsers)
			}
		})
	}
}

func TestOIDCIdentityRevokedWithPassword(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)
	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{})
	if err != nil {
		t.Fatalf("first sign-in: %v", err)
	}
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return store.revokeSignIns(t.Context(), tx, res.User.ID)
	}); err != nil {
		t.Fatal(err)
	}
	state, start = startOIDC(t, store, "/")
	p.Issue(start.URL, "code-2", nil)
	_, err = store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{})
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("sign-in after revocation: refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
	}
	// revokeSignIns keeps browser sessions, so the first sign-in's is the only one.
	var sessions int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, res.User.ID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 {
		t.Fatalf("sessions = %d, want only the one from before the revocation", sessions)
	}
}

func TestOIDCLockoutUsesAccountEmail(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{LinkVerifiedEmail: true})
	userWithTestPassword(t, pool, store, "ada@example.test", RoleEditor)
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code-1", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{}); err != nil {
		t.Fatalf("linking sign-in: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 15`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := store.Login(t.Context(), "ada@example.test", "wrong password", LoginMetadata{IPAddress: "192.0.2.9"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("wrong password err = %v", err)
		}
	}
	// The provider now reports another email for the same identity.
	state, start = startOIDC(t, store, "/")
	p.Issue(start.URL, "code-2", map[string]any{"email": "ada.lovelace@example.test"})
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-2", LoginMetadata{IPAddress: "192.0.2.9"}); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("err = %v, want ErrAccountLocked", err)
	}
}

func TestOIDCDisplayNameFitsByteLimit(t *testing.T) {
	name := oidcDisplayName(strings.Repeat("ש", 150), "ada@example.test")
	if len(name) > maxNameBytes || !utf8.ValidString(name) {
		t.Fatalf("name is %d bytes, valid UTF-8 = %v; want at most %d valid bytes", len(name), utf8.ValidString(name), maxNameBytes)
	}
	if err := validateUserInput("ada@example.test", name); err != nil {
		t.Fatalf("validateUserInput: %v", err)
	}
}

func TestConfigureOIDCRequiresName(t *testing.T) {
	store := NewStore(nil)
	err := store.ConfigureOIDC(OIDCConfig{
		IssuerURL: "https://idp.example.test", ClientID: "c", ClientSecret: "s",
		CallbackURL: "https://admin.example.test/cb", AdminURL: "https://admin.example.test",
	})
	if err == nil {
		t.Fatal("ConfigureOIDC accepted an empty provider name")
	}
}

func TestResetRestoresOIDCPolicy(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	if _, err := store.PutOIDCPolicy(t.Context(), OIDCPolicy{DefaultRole: RoleEditor, AllowedDomains: []string{"example.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartOIDCSignIn(t.Context(), "/", false); !errors.Is(err, ErrOIDCDisabled) {
		t.Fatalf("StartOIDCSignIn err = %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO oidc_sign_in_states (state_hash, binding_hash, sealed, redirect_to, expires_at)
		VALUES ('\x01', '\x02', 's', '/', now())`); err != nil {
		t.Fatal(err)
	}
	testdb.Reset(t, pool)
	got, err := store.GetOIDCPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !got.InviteOnly || got.DefaultRole != RoleContributor || len(got.AllowedDomains) != 0 {
		t.Errorf("policy after Reset = %+v, want the migration defaults", got)
	}
	var states int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_sign_in_states`).Scan(&states); err != nil || states != 0 {
		t.Errorf("sign-in states after Reset = %d, %v; want 0", states, err)
	}
}

// resealState rewrites the sealed payload of a pending sign-in state, the way
// an older build or a damaged row would have left it.
func resealState(t *testing.T, store *Store, pool *pgxpool.Pool, state string, edit func(fields []string) []string) {
	t.Helper()
	hash := HashToken(state)
	var sealed string
	if err := pool.QueryRow(t.Context(), `SELECT sealed FROM oidc_sign_in_states WHERE state_hash = $1`, hash[:]).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	opened, err := store.oidc.sealer.Open(sealed, hash)
	if err != nil {
		t.Fatal(err)
	}
	next, err := store.oidc.sealer.Seal(strings.Join(edit(strings.Split(opened, " ")), " "), hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE oidc_sign_in_states SET sealed = $2 WHERE state_hash = $1`, hash[:], next); err != nil {
		t.Fatal(err)
	}
}

func TestOIDCSignInStartedOnThePreviousVersionStillCompletes(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	state, start := startOIDC(t, store, "/")
	// The previous format sealed only the verifier and the nonce.
	resealState(t, store, pool, state, func(f []string) []string { return f[:2] })
	p.Issue(start.URL, "code-1", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{}); err != nil {
		t.Fatalf("two-field state: %v, want a completed sign-in", err)
	}
}

func TestOIDCInviteStateWithoutTheTokenHashIsRefused(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{})
	admin, err := store.CreateUser(t.Context(), "sso-admin@example.test", "SSO Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, admin.ID, "ada@example.test")
	start, err := store.StartOIDCInviteSignIn(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := u.Query().Get("state")
	resealState(t, store, pool, state, func(f []string) []string { return f[:2] })
	p.Issue(start.URL, "code-1", nil)
	if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-1", LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("invite state without a hash err = %v, want ErrOIDCState", err)
	}
}

// Only Google defines hd, so another provider may send anything under that name.
func TestOIDCHostedDomainClaimOfAnotherTypeStillSignsIn(t *testing.T) {
	p := oidctest.New(t)
	for name, hd := range map[string]any{
		"boolean": true,
		"number":  7,
		"list":    []string{"corp.example"},
		"object":  map[string]any{"id": "corp"},
	} {
		t.Run(name, func(t *testing.T) {
			store, _ := oidcTestStore(t, p, OIDCPolicy{})
			state, start := startOIDC(t, store, "/")
			p.Issue(start.URL, "code-"+name, map[string]any{"hd": hd})
			if _, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code-"+name, LoginMetadata{}); err != nil {
				t.Fatalf("sign-in with hd = %v: %v", hd, err)
			}
		})
	}
}

// Google vouches for an address outside Gmail only when the token carries the
// hosted domain, so an allowed domain must not admit a personal Google account
// that was registered with a work address.
func TestOIDCGoogleAllowedDomainNeedsHostedDomain(t *testing.T) {
	const google = "https://accounts.google.com"
	const googleHostOnly = "accounts.google.com"
	p := oidctest.New(t)
	for _, tc := range []struct {
		name, issuer, email string
		hd                  any
		domains             []string
		want                string
	}{
		{"personal account with a work address", google, "ada@corp.example", "", []string{"corp.example"}, OIDCRefusedDomain},
		{"no hosted domain claim", google, "ada@corp.example", nil, []string{"corp.example"}, OIDCRefusedDomain},
		{"hosted domain that is not a string", google, "ada@corp.example", true, []string{"corp.example"}, OIDCRefusedDomain},
		{"workspace account", google, "ada@corp.example", "corp.example", []string{"corp.example"}, ""},
		{"personal account on the host-only issuer", googleHostOnly, "ada@corp.example", "", []string{"corp.example"}, OIDCRefusedDomain},
		{"workspace account on the host-only issuer", googleHostOnly, "ada@corp.example", "corp.example", []string{"corp.example"}, ""},
		{"workspace account on a secondary domain", google, "ada@corp.example", "parent.example", []string{"corp.example"}, ""},
		{"hosted domain allowed but email domain not", google, "ada@other.example", "corp.example", []string{"corp.example"}, OIDCRefusedDomain},
		{"gmail address", google, "ada@gmail.com", "", []string{"gmail.com"}, ""},
		{"no domain rule", google, "ada@corp.example", "", nil, ""},
		{"another provider", "https://id.example", "ada@corp.example", "", []string{"corp.example"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := oidcTestStore(t, p, OIDCPolicy{AllowedDomains: tc.domains})
			id := oidcIdentity{issuer: tc.issuer, subject: "subject-1", email: tc.email,
				claims: oidcClaims{Email: tc.email, EmailVerified: true, Name: "Ada", HostedDomain: tc.hd}}
			_, err := store.signInWithOIDC(t.Context(), store.oidc, id, nil, nil, LoginMetadata{})
			if got := refusalReason(err); got != tc.want || tc.want == "" && err != nil {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, tc.want)
			}
		})
	}
}

// Linking by email needs an address Google itself manages, with or without
// allowed domains: a Workspace account or Gmail.
func TestOIDCGoogleLinksByEmailOnlyForManagedAddresses(t *testing.T) {
	p := oidctest.New(t)
	for _, tc := range []struct {
		name, issuer, email string
		hd                  any
		want                string
	}{
		{"no hosted domain", googleIssuer, "ada@corp.example", nil, OIDCRefusedNotLinked},
		{"no hosted domain on the host-only issuer", googleIssuerHost, "ada@corp.example", "", OIDCRefusedNotLinked},
		{"workspace account", googleIssuer, "ada@corp.example", "corp.example", ""},
		{"gmail address", googleIssuer, "ada@gmail.com", nil, ""},
		{"another provider", "https://id.example", "ada@corp.example", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool := oidcTestStore(t, p, OIDCPolicy{LinkVerifiedEmail: true})
			u, err := store.CreateUser(t.Context(), tc.email, "Ada", RoleEditor)
			if err != nil {
				t.Fatal(err)
			}
			id := oidcIdentity{issuer: tc.issuer, subject: "subject-1", email: tc.email,
				claims: oidcClaims{Email: tc.email, EmailVerified: true, Name: "Ada", HostedDomain: tc.hd}}
			res, err := store.signInWithOIDC(t.Context(), store.oidc, id, nil, nil, LoginMetadata{})
			if tc.want == "" {
				if err != nil || res.User.ID != u.ID {
					t.Fatalf("signed in as %s (err %v), want %s", res.User.ID, err, u.ID)
				}
				return
			}
			if got := refusalReason(err); got != tc.want {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, tc.want)
			}
			if _, identities, sessions, managed := oidcCounts(t, pool); identities != 0 || sessions != 0 || managed != 0 {
				t.Fatalf("identities, sessions, managed = %d, %d, %d; want none", identities, sessions, managed)
			}
		})
	}
}

func TestOIDCGoogleIssuerSpellingsAreOneAccount(t *testing.T) {
	p := oidctest.New(t)
	for _, tc := range []struct{ name, stored, token string }{
		{"stored long, token short", googleIssuer, googleIssuerHost},
		{"stored short, token long", googleIssuerHost, googleIssuer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool := oidcTestStore(t, p, OIDCPolicy{InviteOnly: true})
			u, err := store.CreateUser(t.Context(), "ada@corp.example", "Ada", RoleEditor)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
				VALUES (gen_random_uuid(), $1, $2, 'subject-1', 'ada@corp.example')`, u.ID, tc.stored); err != nil {
				t.Fatal(err)
			}
			// The provider email has changed since, so only the identity finds the account.
			id := oidcIdentity{issuer: tc.token, subject: "subject-1", email: "ada.new@corp.example",
				claims: oidcClaims{EmailVerified: true, Name: "Ada", HostedDomain: "corp.example"}}
			res, err := store.signInWithOIDC(t.Context(), store.oidc, id, nil, nil, LoginMetadata{})
			if err != nil || res.User.ID != u.ID {
				t.Fatalf("signed in as %s (err %v), want %s", res.User.ID, err, u.ID)
			}
			var identities int
			var email string
			if err := pool.QueryRow(t.Context(), `SELECT count(*), max(email) FROM user_identities`).Scan(&identities, &email); err != nil {
				t.Fatal(err)
			}
			if identities != 1 || email != "ada.new@corp.example" {
				t.Fatalf("identities = %d with email %q, want the one linked account updated", identities, email)
			}
		})
	}
	// Before new links had one spelling, a sign-in after an email change could
	// link the second spelling to another account.
	for _, tc := range []struct{ name, token, want string }{
		{"both linked, token long", googleIssuer, "ada@corp.example"},
		{"both linked, token short", googleIssuerHost, "grace@corp.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool := oidcTestStore(t, p, OIDCPolicy{InviteOnly: true})
			for _, link := range []struct{ email, issuer string }{
				{"ada@corp.example", googleIssuer},
				{"grace@corp.example", googleIssuerHost},
			} {
				u, err := store.CreateUser(t.Context(), link.email, "Linked", RoleEditor)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
					VALUES (gen_random_uuid(), $1, $2, 'subject-1', $3)`, u.ID, link.issuer, link.email); err != nil {
					t.Fatal(err)
				}
			}
			id := oidcIdentity{issuer: tc.token, subject: "subject-1", email: "ada.new@corp.example",
				claims: oidcClaims{EmailVerified: true, Name: "Ada", HostedDomain: "corp.example"}}
			res, err := store.signInWithOIDC(t.Context(), store.oidc, id, nil, nil, LoginMetadata{})
			if err != nil || res.User.Email != tc.want {
				t.Fatalf("signed in as %q (err %v), want %q", res.User.Email, err, tc.want)
			}
		})
	}
	t.Run("new links use the long form", func(t *testing.T) {
		store, pool := oidcTestStore(t, p, OIDCPolicy{})
		id := oidcIdentity{issuer: googleIssuerHost, subject: "subject-1", email: "ada@gmail.com",
			claims: oidcClaims{EmailVerified: true, Name: "Ada"}}
		if _, err := store.signInWithOIDC(t.Context(), store.oidc, id, nil, nil, LoginMetadata{}); err != nil {
			t.Fatal(err)
		}
		var issuer string
		if err := pool.QueryRow(t.Context(), `SELECT issuer FROM user_identities`).Scan(&issuer); err != nil {
			t.Fatal(err)
		}
		if issuer != googleIssuer {
			t.Fatalf("stored issuer = %q, want %q", issuer, googleIssuer)
		}
	})
}

func TestOIDCNeverLinksAnAdministratorByEmail(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{LinkVerifiedEmail: true})
	u, err := store.CreateUser(t.Context(), "ada@example.test", "Ada", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(code string) error {
		t.Helper()
		state, start := startOIDC(t, store, "/")
		p.Issue(start.URL, code, nil)
		_, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, code, LoginMetadata{})
		return err
	}
	if err := signIn("code-1"); refusalReason(err) != OIDCRefusedNotLinked {
		t.Fatalf("administrator link err = %v, want refusal %q", err, OIDCRefusedNotLinked)
	}
	if _, identities, sessions, managed := oidcCounts(t, pool); identities != 0 || sessions != 0 || managed != 0 {
		t.Fatalf("identities, sessions, managed = %d, %d, %d; want none", identities, sessions, managed)
	}

	// An identity connected before the promotion keeps working, so nobody who
	// signs in only with the provider is locked out.
	if _, err := store.CreateUser(t.Context(), "root@example.test", "Root", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateUserRole(t.Context(), u.ID, RoleEditor); err != nil {
		t.Fatal(err)
	}
	if err := signIn("code-2"); err != nil {
		t.Fatalf("editor link: %v", err)
	}
	if _, err := store.UpdateUserRole(t.Context(), u.ID, RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	if err := signIn("code-3"); err != nil {
		t.Fatalf("connected administrator: %v", err)
	}
}

func TestPasswordResetLetsAProviderUserChangeTheirEmail(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{})
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code", nil)
	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := store.CreateResetToken(t.Context(), res.User.Email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), token, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	profile, err := store.Profile(t.Context(), res.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.EmailManagedBy != nil {
		t.Fatalf("email_managed_by = %q after the reset removed the identity, want none", *profile.EmailManagedBy)
	}
}
