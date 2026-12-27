package auth

import (
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/testdb"
)

func oidcMultiTestConfig(p *oidctest.Provider, name, callbackPath string) OIDCConfig {
	return OIDCConfig{
		Name: name, IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: name + " secret",
		CallbackURL: "https://admin.example.test" + callbackPath,
		AdminURL:    "https://admin.example.test",
	}
}

func oidcTwoProviderStore(t *testing.T, main, extra *oidctest.Provider, policy OIDCPolicy) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureOIDCProviders(
		oidcMultiTestConfig(main, "Main IdP", "/api/v1/admin/session/oidc/callback"),
		[]OIDCProviderConfig{{Key: "team", Config: oidcMultiTestConfig(extra, "Team IdP", "/api/v1/admin/session/oidc/callback/team")}},
	); err != nil {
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

func startOIDCForProvider(t *testing.T, store *Store, providerKey, returnTo string) (string, OIDCStart) {
	t.Helper()
	start, err := store.StartOIDCSignInForProvider(t.Context(), providerKey, returnTo, false)
	if err != nil {
		t.Fatalf("StartOIDCSignInForProvider(%s): %v", providerKey, err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func startOIDCConnectForProvider(t *testing.T, store *Store, providerKey string, userID, sessionID uuid.UUID) (string, OIDCStart) {
	t.Helper()
	start, err := store.StartOIDCConnectForProvider(t.Context(), providerKey, userID, sessionID)
	if err != nil {
		t.Fatalf("StartOIDCConnectForProvider(%s): %v", providerKey, err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func finishOIDCConnectForProvider(t *testing.T, p *oidctest.Provider, store *Store, providerKey, state string, start OIDCStart, sessionID uuid.UUID, extra map[string]any) (OIDCConnectResult, error) {
	t.Helper()
	p.Issue(start.URL, "code-connect", extra)
	res, err := store.FinishOIDCCallbackForProvider(t.Context(), providerKey, state, start.Binding, "code-connect", sessionID, LoginMetadata{})
	if err != nil {
		return OIDCConnectResult{}, err
	}
	if res.Connect == nil {
		return OIDCConnectResult{}, errors.New("callback finished as a sign-in, not a connect")
	}
	return *res.Connect, nil
}

func finishOIDCSignInForProvider(t *testing.T, p *oidctest.Provider, store *Store, providerKey, state string, start OIDCStart, code string, extra map[string]any) (OIDCResult, error) {
	t.Helper()
	p.Issue(start.URL, code, extra)
	res, err := store.FinishOIDCCallbackForProvider(t.Context(), providerKey, state, start.Binding, code, uuid.Nil, LoginMetadata{})
	if err != nil {
		return OIDCResult{}, err
	}
	if res.SignIn == nil {
		return OIDCResult{}, errors.New("callback finished as a connect, not a sign-in")
	}
	return *res.SignIn, nil
}

func TestOIDCIssuerSpellingsCoverTrailingSlashAndOldGoogleForm(t *testing.T) {
	got := oidcIssuerSpellings("https://accounts.google.com/")
	for _, want := range []string{"https://accounts.google.com", "accounts.google.com", "https://accounts.google.com/"} {
		if !slices.Contains(got, want) {
			t.Errorf("oidcIssuerSpellings with a trailing slash = %v, missing %q", got, want)
		}
	}
	plain := oidcIssuerSpellings("https://id.example")
	if !slices.Contains(plain, "https://id.example/") {
		t.Errorf("oidcIssuerSpellings without a trailing slash = %v, missing the slash spelling", plain)
	}
}

func TestOIDCProviderIssuerSpellingsCannotOverlap(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store := NewStore(testdb.Open(t))
	mainCfg := oidcMultiTestConfig(main, "Main IdP", "/api/v1/admin/session/oidc/callback")
	extraCfg := oidcMultiTestConfig(extra, "Team IdP", "/api/v1/admin/session/oidc/callback/team")
	mainCfg.IssuerURL = "https://idp.example.test/a/"
	extraCfg.IssuerURL = "https://idp.example.test/a//"
	if err := store.ConfigureOIDCProviders(mainCfg, []OIDCProviderConfig{{Key: "team", Config: extraCfg}}); err == nil ||
		!strings.Contains(err.Error(), "issuer") {
		t.Fatalf("ConfigureOIDCProviders with overlapping issuer spellings err = %v, want an issuer refusal", err)
	}
}

func TestOIDCFurtherProviderMayUseTheGitHubKey(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureOIDCProviders(
		oidcMultiTestConfig(main, "Main IdP", "/api/v1/admin/session/oidc/callback"),
		[]OIDCProviderConfig{{Key: "github", Config: oidcMultiTestConfig(extra, "GitHub IdP", "/api/v1/admin/session/oidc/callback/github")}},
	); err != nil {
		t.Fatalf("ConfigureOIDCProviders with a provider keyed github: %v", err)
	}
	u, sessionID := oidcConnectUser(t, pool, store, "ada@example.test")

	state, start := startOIDCConnectForProvider(t, store, "github", u.ID, sessionID)
	connected, err := finishOIDCConnectForProvider(t, extra, store, "github", state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect provider keyed github: %v", err)
	}
	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if connected.Provider != "GitHub IdP" || len(accounts) != 1 || accounts[0].ProviderKey != "github" || accounts[0].Provider != "GitHub IdP" {
		t.Fatalf("connected = %+v, accounts = %+v; want the custom provider keyed github", connected, accounts)
	}

	state, start = startOIDCForProvider(t, store, "github", "/")
	signedIn, err := finishOIDCSignInForProvider(t, extra, store, "github", state, start, "code-signin", nil)
	if err != nil {
		t.Fatalf("sign in with provider keyed github: %v", err)
	}
	if signedIn.User.ID != u.ID {
		t.Fatalf("signed-in user = %+v, want %s", signedIn.User, u.ID)
	}
}

func TestOIDCFurtherProviderConnectSignInAndDisconnect(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "ada@example.test")

	state, start := startOIDCConnectForProvider(t, store, "team", u.ID, sessionID)
	authURL, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(start.URL, extra.URL()+"/authorize?") || authURL.Query().Get("redirect_uri") != "https://admin.example.test/api/v1/admin/session/oidc/callback/team" {
		t.Fatalf("extra connect URL = %q", start.URL)
	}
	connected, err := finishOIDCConnectForProvider(t, extra, store, "team", state, start, sessionID, nil)
	if err != nil {
		t.Fatalf("connect extra: %v", err)
	}
	if !connected.Changed || connected.User.ID != u.ID || connected.Provider != "Team IdP" {
		t.Fatalf("connected = %+v", connected)
	}

	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].Provider != "Team IdP" || accounts[0].ProviderKey != "team" || !accounts[0].Current {
		t.Fatalf("accounts = %+v", accounts)
	}
	usage, err := store.ListOIDCProviderUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(usage) != 2 || usage[0].Key != OIDCMainProviderKey || usage[0].Users != 0 || usage[1].Key != "team" || usage[1].Users != 1 {
		t.Fatalf("provider usage = %+v", usage)
	}

	state, start = startOIDCForProvider(t, store, "team", "/")
	res, err := finishOIDCSignInForProvider(t, extra, store, "team", state, start, "code-signin", nil)
	if err != nil {
		t.Fatalf("sign in with the connected extra account: %v", err)
	}
	if res.User.ID != u.ID {
		t.Fatalf("signed in user = %s, want %s", res.User.ID, u.ID)
	}
	var providerKey, providerName string
	if err := pool.QueryRow(t.Context(), `SELECT provider_key, provider_name FROM login_history WHERE user_id = $1 AND method = 'oidc' AND success
		ORDER BY created_at DESC, id DESC LIMIT 1`, u.ID).Scan(&providerKey, &providerName); err != nil || providerKey != "team" || providerName != "Team IdP" {
		t.Errorf("sign-in history provider = %q/%q, %v; want team/Team IdP", providerKey, providerName, err)
	}
	var managedBy *string
	var identityManaged bool
	if err := pool.QueryRow(t.Context(), `SELECT u.email_managed_by, i.manages_email FROM users u JOIN user_identities i ON i.user_id = u.id WHERE u.id = $1`, u.ID).
		Scan(&managedBy, &identityManaged); err != nil {
		t.Fatal(err)
	}
	if managedBy != nil || identityManaged {
		t.Errorf("extra provider manages email: user %v, identity %v; want neither", managedBy, identityManaged)
	}

	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID); err != nil {
		t.Fatalf("disconnect extra: %v", err)
	}
	state, start = startOIDCForProvider(t, store, "team", "/")
	_, err = finishOIDCSignInForProvider(t, extra, store, "team", state, start, "code-after-disconnect", nil)
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("sign-in after disconnect refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
	}
	if err := pool.QueryRow(t.Context(), `SELECT provider_key, provider_name FROM login_history WHERE email = $1 AND method = 'oidc' AND NOT success
		ORDER BY created_at DESC, id DESC LIMIT 1`, u.Email).Scan(&providerKey, &providerName); err != nil || providerKey != "team" || providerName != "Team IdP" {
		t.Errorf("refusal history provider = %q/%q, %v; want team/Team IdP", providerKey, providerName, err)
	}
}

// Nobody can start an invite sign-in at a further provider. This test builds
// that impossible state directly, so a later start route cannot skip the check
// where the invite is accepted.
func TestOIDCInviteStateAtFurtherProviderIsRefused(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	admin, err := store.CreateUser(t.Context(), "admin@example.test", "Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, admin.ID, "invited@example.test")
	var inviteID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM user_invites WHERE email = 'invited@example.test'`).Scan(&inviteID); err != nil {
		t.Fatal(err)
	}

	state, start := startOIDCForProvider(t, store, "team", "/")
	stateHash := HashToken(state)
	var sealed string
	if err := pool.QueryRow(t.Context(), `SELECT sealed FROM oidc_sign_in_states WHERE state_hash = $1`, stateHash[:]).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	o := store.oidcFurther["team"]
	opened, err := o.sealer.Open(sealed, stateHash)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(opened, " ")
	if len(parts) < 2 {
		t.Fatalf("opened state has %d parts, want verifier and nonce", len(parts))
	}
	inviteHash := HashToken(token)
	sealed, err = o.sealer.Seal(parts[0]+" "+parts[1]+" "+hex.EncodeToString(inviteHash[:]), stateHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE oidc_sign_in_states SET invite_id = $1, sealed = $2 WHERE state_hash = $3`, inviteID, sealed, stateHash[:]); err != nil {
		t.Fatal(err)
	}

	_, err = finishOIDCSignInForProvider(t, extra, store, "team", state, start, "code-invite", map[string]any{"email": "invited@example.test"})
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("invite at a further provider refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'invited@example.test'`).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users != 0 {
		t.Errorf("users under the invite address = %d, want none", users)
	}
}

func TestOIDCUserCanConnectOneAccountAtEachProvider(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	u, sessionID := oidcConnectUser(t, pool, store, "ada@example.test")

	state, start := startOIDCConnectForProvider(t, store, "team", u.ID, sessionID)
	if _, err := finishOIDCConnectForProvider(t, extra, store, "team", state, start, sessionID, map[string]any{"sub": "team-subject"}); err != nil {
		t.Fatalf("connect team: %v", err)
	}
	if _, err := store.StartOIDCConnectForProvider(t.Context(), "team", u.ID, sessionID); !errors.Is(err, ErrOIDCProviderConnected) {
		t.Fatalf("second team connect err = %v, want ErrOIDCProviderConnected", err)
	}
	state, start = startOIDCConnectForProvider(t, store, OIDCMainProviderKey, u.ID, sessionID)
	if _, err := finishOIDCConnectForProvider(t, main, store, OIDCMainProviderKey, state, start, sessionID, map[string]any{"sub": "main-subject"}); err != nil {
		t.Fatalf("connect main after team: %v", err)
	}

	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if !account.Current {
			t.Errorf("connected account is not current: %+v", account)
		}
		keys = append(keys, account.ProviderKey)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{OIDCMainProviderKey, "team"}) {
		t.Fatalf("connected provider keys = %v, want main and team", keys)
	}
}

func TestOIDCFurtherProviderNeverLinksCreatesOrAcceptsAnInvite(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{InviteOnly: false, LinkVerifiedEmail: true})
	existing, err := store.CreateUser(t.Context(), "existing@example.test", "Existing", RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := store.CreateUser(t.Context(), "admin@example.test", "Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	inviteToken := copiedInvite(t, store, admin.ID, "invited@example.test")

	for _, tc := range []struct {
		name  string
		email string
	}{
		{"policy would create", "new@example.test"},
		{"verified email matches a user", "existing@example.test"},
		{"an invite is waiting", "invited@example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, start := startOIDCForProvider(t, store, "team", "/")
			_, err := finishOIDCSignInForProvider(t, extra, store, "team", state, start, "code-"+tc.email, map[string]any{"email": tc.email})
			if got := refusalReason(err); got != OIDCRefusedNotLinked {
				t.Fatalf("refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
			}
		})
	}
	var users, identities, managed int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM user_identities),
		(SELECT count(*) FROM users WHERE email_managed_by IS NOT NULL)`).Scan(&users, &identities, &managed); err != nil {
		t.Fatal(err)
	}
	if users != 2 || identities != 0 || managed != 0 {
		t.Errorf("users, identities, managed = %d, %d, %d; want 2, 0, 0", users, identities, managed)
	}
	var email string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, existing.ID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if email != "existing@example.test" {
		t.Errorf("existing account's email = %q, want it unchanged", email)
	}

	inviteStart, err := store.StartOIDCInviteSignIn(t.Context(), inviteToken)
	if err != nil {
		t.Fatalf("StartOIDCInviteSignIn: %v", err)
	}
	if !strings.HasPrefix(inviteStart.URL, main.URL()+"/authorize?") {
		t.Errorf("invite sign-in URL = %q, want the main provider", inviteStart.URL)
	}
}

// A former main provider listed as a further one keeps identities that manage
// the email. Signing in with one still leaves the account's email alone.
func TestOIDCFurtherProviderNeverChangesAManagedEmail(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{LinkVerifiedEmail: true})
	u, err := store.CreateUser(t.Context(), "managed@example.test", "Managed", RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email, manages_email)
		VALUES ($1, $2, $3, 'former-main', $4, true)`, uuid.New(), u.ID, extra.URL(), u.Email); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET email_managed_by = 'Team IdP' WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}

	state, start := startOIDCForProvider(t, store, "team", "/")
	res, err := finishOIDCSignInForProvider(t, extra, store, "team", state, start, "code-managed",
		map[string]any{"sub": "former-main", "email": "renamed@example.test"})
	if err != nil {
		t.Fatalf("sign in with the former main provider: %v", err)
	}
	if res.User.ID != u.ID {
		t.Fatalf("signed in as %s, want %s", res.User.ID, u.ID)
	}
	var email string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, u.ID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if email != "managed@example.test" {
		t.Errorf("email = %q after the sign-in, want it unchanged", email)
	}
}

func TestOIDCProviderCallbackMixUpBothDirections(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})

	mainState, mainStart := startOIDCForProvider(t, store, OIDCMainProviderKey, "/")
	if _, err := store.FinishOIDCCallbackForProvider(t.Context(), "team", mainState, mainStart.Binding, "never-issued", uuid.Nil, LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("main state on the extra callback err = %v, want ErrOIDCState", err)
	}
	var states int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_sign_in_states`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 1 {
		t.Fatalf("states after the mix-up = %d, want the unspent main state", states)
	}
	if _, err := finishOIDCSignInForProvider(t, main, store, OIDCMainProviderKey, mainState, mainStart, "main-code", nil); err != nil {
		t.Fatalf("main state on its own callback after the mix-up: %v", err)
	}

	extraState, extraStart := startOIDCForProvider(t, store, "team", "/")
	if _, err := store.FinishOIDCCallbackForProvider(t.Context(), OIDCMainProviderKey, extraState, extraStart.Binding, "never-issued", uuid.Nil, LoginMetadata{}); !errors.Is(err, ErrOIDCState) {
		t.Fatalf("extra state on the main callback err = %v, want ErrOIDCState", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_sign_in_states`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 1 {
		t.Fatalf("states after the reverse mix-up = %d, want the unspent extra state", states)
	}
	_, err := finishOIDCSignInForProvider(t, extra, store, "team", extraState, extraStart, "extra-code", nil)
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("extra state on its own callback refusal = %q (err %v), want the provider answer processed as not_linked", got, err)
	}
}

func TestOIDCSameSubjectAtTwoProvidersCanBelongToTwoUsers(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	first, firstSession := oidcConnectUser(t, pool, store, "first@example.test")
	second, secondSession := oidcConnectUser(t, pool, store, "second@example.test")

	state, start := startOIDCConnectForProvider(t, store, OIDCMainProviderKey, first.ID, firstSession)
	if _, err := finishOIDCConnectForProvider(t, main, store, OIDCMainProviderKey, state, start, firstSession, map[string]any{"sub": "shared-subject", "email": "first@example.test"}); err != nil {
		t.Fatalf("connect first at main: %v", err)
	}
	state, start = startOIDCConnectForProvider(t, store, "team", second.ID, secondSession)
	if _, err := finishOIDCConnectForProvider(t, extra, store, "team", state, start, secondSession, map[string]any{"sub": "shared-subject", "email": "second@example.test"}); err != nil {
		t.Fatalf("connect second at extra: %v", err)
	}
	var pairs [][2]string
	rows, err := pool.Query(t.Context(), `SELECT user_id::text, issuer FROM user_identities WHERE subject = 'shared-subject' ORDER BY issuer`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, pair)
	}
	if len(pairs) != 2 || pairs[0][0] == pairs[1][0] {
		t.Fatalf("shared subject identity rows = %v, want two users", pairs)
	}

	state, start = startOIDCForProvider(t, store, OIDCMainProviderKey, "/")
	res, err := finishOIDCSignInForProvider(t, main, store, OIDCMainProviderKey, state, start, "main-shared", map[string]any{"sub": "shared-subject", "email": "first@example.test"})
	if err != nil || res.User.ID != first.ID {
		t.Fatalf("main shared subject sign-in = %+v, %v; want first user", res, err)
	}
	state, start = startOIDCForProvider(t, store, "team", "/")
	res, err = finishOIDCSignInForProvider(t, extra, store, "team", state, start, "extra-shared", map[string]any{"sub": "shared-subject", "email": "second@example.test"})
	if err != nil || res.User.ID != second.ID {
		t.Fatalf("extra shared subject sign-in = %+v, %v; want second user", res, err)
	}
}

func TestOIDCLastSignInWayCountsEveryConfiguredProvider(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	u, err := store.CreateUser(t.Context(), "provider-only@example.test", "Provider Only", RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := openTestSession(t, pool, u.ID, "verified")

	state, start := startOIDCConnectForProvider(t, store, "team", u.ID, sessionID)
	extraAccount, err := finishOIDCConnectForProvider(t, extra, store, "team", state, start, sessionID, map[string]any{"sub": "extra-subject"})
	if err != nil {
		t.Fatalf("connect extra: %v", err)
	}
	if err := store.ConfigurePasskeys("localhost", []string{"http://localhost"}); err != nil {
		t.Fatal(err)
	}
	passkeyID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
		VALUES ($1, $2, 'localhost', $3, 'key')`, passkeyID, u.ID, []byte(uuid.NewString())); err != nil {
		t.Fatal(err)
	}
	if err := store.DeletePasskey(t.Context(), u.ID, passkeyID, sessionID); err != nil {
		t.Fatalf("delete passkey while the extra provider remains: %v", err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, extraAccount.IdentityID, sessionID); !errors.Is(err, ErrLastSignInWay) {
		t.Fatalf("disconnect only extra way err = %v, want ErrLastSignInWay", err)
	}

	state, start = startOIDCConnectForProvider(t, store, OIDCMainProviderKey, u.ID, sessionID)
	mainAccount, err := finishOIDCConnectForProvider(t, main, store, OIDCMainProviderKey, state, start, sessionID, map[string]any{"sub": "main-subject"})
	if err != nil {
		t.Fatalf("connect main: %v", err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, extraAccount.IdentityID, sessionID); err != nil {
		t.Fatalf("disconnect extra while main remains: %v", err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, mainAccount.IdentityID, sessionID); !errors.Is(err, ErrLastSignInWay) {
		t.Fatalf("disconnect last main way err = %v, want ErrLastSignInWay", err)
	}
}

func TestOIDCMainStateWithoutProviderKeyStillFinishes(t *testing.T) {
	main, extra := oidctest.New(t), oidctest.New(t)
	store, pool := oidcTwoProviderStore(t, main, extra, OIDCPolicy{})
	state, start := startOIDCForProvider(t, store, OIDCMainProviderKey, "/")
	hash := HashToken(state)
	if _, err := pool.Exec(t.Context(), `WITH old AS (
		DELETE FROM oidc_sign_in_states WHERE state_hash = $1
		RETURNING state_hash, binding_hash, sealed, redirect_to, expires_at, invite_id, keep_signed_in_offs, connect_user_id, connect_session_id
	)
	INSERT INTO oidc_sign_in_states (state_hash, binding_hash, sealed, redirect_to, expires_at, invite_id, keep_signed_in_offs, connect_user_id, connect_session_id)
	SELECT state_hash, binding_hash, sealed, redirect_to, expires_at, invite_id, keep_signed_in_offs, connect_user_id, connect_session_id FROM old`, hash[:]); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := pool.QueryRow(t.Context(), `SELECT provider_key FROM oidc_sign_in_states WHERE state_hash = $1`, hash[:]).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != OIDCMainProviderKey {
		t.Fatalf("copied old state provider_key = %q, want the migration default main", key)
	}
	if _, err := finishOIDCSignInForProvider(t, main, store, OIDCMainProviderKey, state, start, "upgrade-code", nil); err != nil {
		t.Fatalf("finish upgraded main state: %v", err)
	}
}
