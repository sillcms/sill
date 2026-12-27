package auth

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth/githubtest"
	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/testdb"
)

func githubTestConfig(g *githubtest.GitHub) GitHubConfig {
	urls := g.URLs()
	return GitHubConfig{
		ClientID: g.ClientID, ClientSecret: "github secret",
		CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback/github",
		AdminURL:    "https://admin.example.test",
		Endpoints: &GitHubEndpoints{
			AuthorizeURL: urls.AuthorizeURL,
			TokenURL:     urls.TokenURL,
			UserURL:      urls.UserURL,
		},
	}
}

func githubTestStore(t *testing.T, g *githubtest.GitHub) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureGitHub(githubTestConfig(g)); err != nil {
		t.Fatal(err)
	}
	return store, pool
}

func startGitHub(t *testing.T, store *Store, returnTo string) (string, OIDCStart) {
	t.Helper()
	start, err := store.StartOIDCSignInForProvider(t.Context(), "github", returnTo, false)
	if err != nil {
		t.Fatalf("StartOIDCSignInForProvider(github): %v", err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func startGitHubConnect(t *testing.T, store *Store, userID, sessionID uuid.UUID) (string, OIDCStart) {
	t.Helper()
	start, err := store.StartOIDCConnectForProvider(t.Context(), "github", userID, sessionID)
	if err != nil {
		t.Fatalf("StartOIDCConnectForProvider(github): %v", err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state"), start
}

func finishGitHub(t *testing.T, g *githubtest.GitHub, store *Store, state string, start OIDCStart, code string, id any, login string, sessionID uuid.UUID) (OIDCCallbackResult, error) {
	t.Helper()
	g.Issue(start.URL, code, id, login)
	return store.FinishOIDCCallbackForProvider(t.Context(), "github", state, start.Binding, code, sessionID, LoginMetadata{})
}

func connectGitHub(t *testing.T, g *githubtest.GitHub, store *Store, userID, sessionID uuid.UUID, id any, login string) OIDCConnectResult {
	t.Helper()
	state, start := startGitHubConnect(t, store, userID, sessionID)
	res, err := finishGitHub(t, g, store, state, start, "connect-"+login, id, login, sessionID)
	if err != nil {
		t.Fatalf("connect GitHub: %v", err)
	}
	if res.Connect == nil {
		t.Fatal("GitHub connect finished as a sign-in")
	}
	return *res.Connect
}

func signInGitHub(t *testing.T, g *githubtest.GitHub, store *Store, id any, login string) (OIDCResult, error) {
	t.Helper()
	state, start := startGitHub(t, store, "/")
	res, err := finishGitHub(t, g, store, state, start, "signin-"+login, id, login, uuid.Nil)
	if err != nil {
		return OIDCResult{}, err
	}
	if res.SignIn == nil {
		return OIDCResult{}, errors.New("GitHub sign-in finished as a connect")
	}
	return *res.SignIn, nil
}

func TestGitHubConnectAndSignInWithoutMainProvider(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")

	providers := store.OIDCProviders()
	if len(providers) != 1 || providers[0].Key != "github" || providers[0].Name != "GitHub" {
		t.Fatalf("OIDCProviders without a main provider = %+v, want only github/GitHub", providers)
	}
	if got := store.OIDCLoginURL(); got != "https://admin.example.test/login" {
		t.Fatalf("OIDCLoginURL without a main provider = %q", got)
	}

	state, start := startGitHubConnect(t, store, u.ID, sessionID)
	authURL, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	query := authURL.Query()
	if !strings.HasPrefix(start.URL, g.URLs().AuthorizeURL+"?") || query.Get("redirect_uri") != "https://admin.example.test/api/v1/admin/session/oidc/callback/github" ||
		query.Get("prompt") != "select_account" || query.Get("allow_signup") != "false" || query.Has("scope") {
		t.Fatalf("connect authorize URL = %q", start.URL)
	}
	res, err := finishGitHub(t, g, store, state, start, "connect-first", float64(12345), "octocat", sessionID)
	if err != nil {
		t.Fatalf("connect GitHub: %v", err)
	}
	connected := res.Connect
	if connected == nil || !connected.Changed || connected.Provider != "GitHub" || connected.Email != "" || connected.Username != "octocat" {
		t.Fatalf("connected = %+v", connected)
	}

	var issuer, subject, email, username string
	var managed bool
	if err := pool.QueryRow(t.Context(), `SELECT issuer, subject, email, username, manages_email FROM user_identities WHERE id = $1`, connected.IdentityID).
		Scan(&issuer, &subject, &email, &username, &managed); err != nil {
		t.Fatal(err)
	}
	if issuer != "https://github.com" || subject != "12345" || email != "" || username != "octocat" || managed {
		t.Errorf("identity row = issuer %q subject %q email %q username %q managed %v", issuer, subject, email, username, managed)
	}
	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].Provider != "GitHub" || accounts[0].ProviderKey != "github" || accounts[0].Email != "" || accounts[0].Username != "octocat" || !accounts[0].Current {
		t.Fatalf("connected accounts = %+v", accounts)
	}

	state, start = startGitHub(t, store, "/account/security")
	authURL, err = url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if query := authURL.Query(); query.Has("prompt") || query.Has("scope") || query.Has("nonce") {
		t.Errorf("sign-in authorize query = %s, want no prompt, scope or nonce", query.Encode())
	}
	res, err = finishGitHub(t, g, store, state, start, "signin-first", float64(12345), "octocat", uuid.Nil)
	if err != nil {
		t.Fatalf("sign in with GitHub: %v", err)
	}
	if res.SignIn == nil || res.SignIn.User.ID != u.ID || res.SignIn.ReturnTo != "https://admin.example.test/account/security" {
		t.Fatalf("sign-in result = %+v", res.SignIn)
	}
	var historyEmail, providerKey, providerName string
	if err := pool.QueryRow(t.Context(), `SELECT email, provider_key, provider_name FROM login_history WHERE user_id = $1 AND method = 'oidc' AND success
		ORDER BY created_at DESC, id DESC LIMIT 1`, u.ID).Scan(&historyEmail, &providerKey, &providerName); err != nil || historyEmail != u.Email || providerKey != "github" || providerName != "GitHub" {
		t.Errorf("login history account/provider = %q %q/%q, %v; want the account email with github/GitHub", historyEmail, providerKey, providerName, err)
	}
	var managedBy *string
	if err := pool.QueryRow(t.Context(), `SELECT email_managed_by FROM users WHERE id = $1`, u.ID).Scan(&managedBy); err != nil {
		t.Fatal(err)
	}
	if managedBy != nil {
		t.Errorf("GitHub manages the account email: %q", *managedBy)
	}
	if token, user := g.Counts(); token != 2 || user != 2 {
		t.Errorf("GitHub calls = %d token, %d user; want 2 of each", token, user)
	}
}

func TestGitHubStaysConfiguredWhenTheMainProviderIsConfiguredAfterIt(t *testing.T) {
	g := githubtest.New(t)
	extra := oidctest.New(t)
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureGitHub(githubTestConfig(g)); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureOIDCProviders(oidcMultiTestConfig(extra, "Main IdP", "/api/v1/admin/session/oidc/callback"), nil); err != nil {
		t.Fatal(err)
	}
	providers := store.OIDCProviders()
	if len(providers) != 2 || providers[0].Key != "main" || providers[1].Key != "github" {
		t.Fatalf("providers after configuring main = %+v, want main then github", providers)
	}

	both := NewStore(pool)
	if err := both.ConfigureGitHub(githubTestConfig(g)); err != nil {
		t.Fatal(err)
	}
	overlapping := oidcMultiTestConfig(extra, "Main IdP", "/api/v1/admin/session/oidc/callback")
	overlapping.IssuerURL = githubIssuer
	if err := both.ConfigureOIDCProviders(overlapping, nil); err == nil {
		t.Fatal("a main provider with GitHub's issuer was accepted")
	}
}

func TestGitHubCannotShareItsKeyWithACustomOIDCProvider(t *testing.T) {
	g := githubtest.New(t)
	main, extra := oidctest.New(t), oidctest.New(t)
	pool := testdb.Open(t)
	mainCfg := oidcMultiTestConfig(main, "Main IdP", "/api/v1/admin/session/oidc/callback")
	custom := []OIDCProviderConfig{{Key: "github", Config: oidcMultiTestConfig(extra, "GitHub IdP", "/api/v1/admin/session/oidc/callback/github")}}

	t.Run("custom provider first", func(t *testing.T) {
		store := NewStore(pool)
		if err := store.ConfigureOIDCProviders(mainCfg, custom); err != nil {
			t.Fatalf("ConfigureOIDCProviders with a provider keyed github: %v", err)
		}
		if err := store.ConfigureGitHub(githubTestConfig(g)); err == nil || !strings.Contains(err.Error(), "rename") {
			t.Fatalf("ConfigureGitHub over a custom provider keyed github err = %v, want a rename refusal", err)
		}
	})

	t.Run("GitHub first", func(t *testing.T) {
		store := NewStore(pool)
		if err := store.ConfigureGitHub(githubTestConfig(g)); err != nil {
			t.Fatal(err)
		}
		if err := store.ConfigureOIDCProviders(mainCfg, custom); err == nil || !strings.Contains(err.Error(), "rename") {
			t.Fatalf("ConfigureOIDCProviders over GitHub err = %v, want a rename refusal", err)
		}
	})
}

func TestGitHubSignInRequiresAConnectedAccount(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	_, err := signInGitHub(t, g, store, float64(777), "octocat")
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("unconnected GitHub sign-in refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
	}
	if err == nil || strings.Contains(err.Error(), "@") || strings.Contains(err.Error(), "octocat") {
		t.Errorf("unconnected refusal names the account: %v", err)
	}
	var users, identities int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM users WHERE email <> 'admin@example.com'), (SELECT count(*) FROM user_identities)`).Scan(&users, &identities); err != nil {
		t.Fatal(err)
	}
	if users != 0 || identities != 0 {
		t.Errorf("unconnected sign-in left %d users and %d identities", users, identities)
	}
	var loginEmail, providerKey string
	if err := pool.QueryRow(t.Context(), `SELECT email, provider_key FROM login_history WHERE method = 'oidc' AND NOT success ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&loginEmail, &providerKey); err != nil {
		t.Fatal(err)
	}
	if loginEmail != "octocat" || providerKey != "github" {
		t.Errorf("failed login history = %q provider %q, want the username and github", loginEmail, providerKey)
	}
}

func TestGitHubAlreadyConnectedAccountIsRefusedWithoutAnOwner(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	first, firstSession := oidcConnectUser(t, pool, store, "first@example.test")
	second, secondSession := oidcConnectUser(t, pool, store, "second@example.test")
	connectGitHub(t, g, store, first.ID, firstSession, float64(12345), "octocat")

	state, start := startGitHubConnect(t, store, second.ID, secondSession)
	res, err := finishGitHub(t, g, store, state, start, "connect-second", float64(12345), "octocat", secondSession)
	if res.Connect != nil || refusalReason(err) != OIDCRefusedAlreadyConnected {
		t.Fatalf("second connect result = %+v, err %v; want already_connected", res.Connect, err)
	}
	if err == nil || strings.Contains(err.Error(), "first") || strings.Contains(err.Error(), "@example.test") {
		t.Errorf("already-connected refusal names its owner: %v", err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_identities WHERE issuer = 'https://github.com' AND subject = '12345'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("identities for the GitHub account = %d, want 1", count)
	}
}

func TestGitHubLockoutCountsOnlyFailuresOfTheAccount(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	connectGitHub(t, g, store, u.ID, sessionID, float64(12345), "octocat")
	if _, err := pool.Exec(t.Context(), `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 15`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		typed  string
		locked bool
	}{{"octocat", false}, {"owner@example.test", true}} {
		for range 3 {
			if err := store.recordLogin(t.Context(), nil, tc.typed, false, "password", LoginMetadata{}); err != nil {
				t.Fatal(err)
			}
		}
		_, err := signInGitHub(t, g, store, float64(12345), "octocat")
		if errors.Is(err, ErrAccountLocked) != tc.locked || (err != nil && !tc.locked) {
			t.Errorf("GitHub sign-in after wrong passwords for %q: err = %v, want locked = %v", tc.typed, err, tc.locked)
		}
	}
}

func TestGitHubSignInUpdatesARenamedUsername(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	connectGitHub(t, g, store, u.ID, sessionID, float64(12345), "octocat")
	if _, err := signInGitHub(t, g, store, float64(12345), "octocat-renamed"); err != nil {
		t.Fatalf("sign in after the rename: %v", err)
	}
	var username string
	if err := pool.QueryRow(t.Context(), `SELECT username FROM user_identities WHERE issuer = 'https://github.com' AND subject = '12345'`).Scan(&username); err != nil {
		t.Fatal(err)
	}
	if username != "octocat-renamed" {
		t.Errorf("username after the sign-in = %q, want octocat-renamed", username)
	}
	accounts, err := store.ListConnectedAccounts(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].Username != "octocat-renamed" {
		t.Errorf("listed accounts after the rename = %+v", accounts)
	}
}

func TestGitHubConnectAgainUpdatesARenamedUsername(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	// Both states start before the first connect because a connected provider cannot start again.
	state, start := startGitHubConnect(t, store, u.ID, sessionID)
	secondState, secondStart := startGitHubConnect(t, store, u.ID, sessionID)
	first, err := finishGitHub(t, g, store, state, start, "connect-first", float64(12345), "octocat", sessionID)
	if err != nil || first.Connect == nil || !first.Connect.Changed {
		t.Fatalf("first connect = %+v, %v", first.Connect, err)
	}
	again, err := finishGitHub(t, g, store, secondState, secondStart, "connect-again", float64(12345), "octocat-renamed", sessionID)
	if err != nil {
		t.Fatalf("connecting the same account again: %v", err)
	}
	if again.Connect == nil || again.Connect.Changed || again.Connect.Username != "octocat-renamed" {
		t.Fatalf("same account again = %+v, want an unchanged connect named octocat-renamed", again.Connect)
	}
	var username string
	if err := pool.QueryRow(t.Context(), `SELECT username FROM user_identities WHERE issuer = 'https://github.com' AND subject = '12345'`).Scan(&username); err != nil {
		t.Fatal(err)
	}
	if username != "octocat-renamed" {
		t.Errorf("username after connecting again = %q, want octocat-renamed", username)
	}
}

func TestGitHubChangedIDUnderTheSameUsernameIsAnotherAccount(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	connectGitHub(t, g, store, u.ID, sessionID, float64(12345), "octocat")
	_, err := signInGitHub(t, g, store, float64(67890), "octocat")
	if got := refusalReason(err); got != OIDCRefusedNotLinked {
		t.Fatalf("changed id refusal = %q (err %v), want %q", got, err, OIDCRefusedNotLinked)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_identities`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("identities after the changed id = %d, want only the first", count)
	}
}

func TestGitHubErrorAnswerWithStatus200IsARefusedExchange(t *testing.T) {
	g := githubtest.New(t)
	store, _ := githubTestStore(t, g)
	g.AnswerTokenWithError()
	state, start := startGitHub(t, store, "/")
	g.Issue(start.URL, "refused", float64(12345), "octocat")
	_, err := store.FinishOIDCCallbackForProvider(t.Context(), "github", state, start.Binding, "refused", uuid.Nil, LoginMetadata{})
	if !errors.Is(err, ErrOIDCToken) {
		t.Fatalf("status-200 error answer err = %v, want ErrOIDCToken", err)
	}
	if token, user := g.Counts(); token != 1 || user != 0 {
		t.Errorf("GitHub calls after the refused exchange = %d token, %d user; want 1 and 0", token, user)
	}
}

func TestGitHubErrorAnswerWithATokenIsRefused(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	connectGitHub(t, g, store, u.ID, sessionID, float64(12345), "octocat")
	g.AnswerTokenWithErrorAndToken()
	_, err := signInGitHub(t, g, store, float64(12345), "octocat")
	if !errors.Is(err, ErrOIDCToken) {
		t.Fatalf("error answer with a token err = %v, want ErrOIDCToken", err)
	}
	if token, user := g.Counts(); token != 2 || user != 1 {
		t.Errorf("GitHub calls after the refused exchange = %d token, %d user; want 2 and 1", token, user)
	}
}

func TestGitHubRefusesAMissingZeroOrNonNumericID(t *testing.T) {
	for name, id := range map[string]any{"missing": nil, "zero": float64(0), "not a number": "12345"} {
		t.Run(name, func(t *testing.T) {
			g := githubtest.New(t)
			store, _ := githubTestStore(t, g)
			state, start := startGitHub(t, store, "/")
			g.Issue(start.URL, "code-"+strings.ReplaceAll(name, " ", "-"), id, "octocat")
			_, err := store.FinishOIDCCallbackForProvider(t.Context(), "github", state, start.Binding, "code-"+strings.ReplaceAll(name, " ", "-"), uuid.Nil, LoginMetadata{})
			if !errors.Is(err, ErrOIDCToken) {
				t.Fatalf("id %v err = %v, want ErrOIDCToken", id, err)
			}
		})
	}
}

func TestGitHubStateDoesNotFinishAtAnotherProvider(t *testing.T) {
	g := githubtest.New(t)
	extra := oidctest.New(t)
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.ConfigureOIDCProviders(oidcMultiTestConfig(extra, "Main IdP", "/api/v1/admin/session/oidc/callback"), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureGitHub(githubTestConfig(g)); err != nil {
		t.Fatal(err)
	}
	state, start := startGitHub(t, store, "/")
	g.Issue(start.URL, "mixed", float64(12345), "octocat")
	_, err := store.FinishOIDCCallbackForProvider(t.Context(), "main", state, start.Binding, "mixed", uuid.Nil, LoginMetadata{})
	if !errors.Is(err, ErrOIDCState) {
		t.Fatalf("GitHub state at another provider err = %v, want ErrOIDCState", err)
	}
	if token, user := g.Counts(); token != 0 || user != 0 {
		t.Errorf("GitHub calls for another provider's callback = %d token, %d user; want none", token, user)
	}
	var states int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_sign_in_states`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 1 {
		t.Errorf("state rows left = %d, want the GitHub state unspent", states)
	}
}

func TestGitHubCannotBeDisconnectedAsTheLastWayIn(t *testing.T) {
	g := githubtest.New(t)
	store, pool := githubTestStore(t, g)
	u, sessionID := oidcConnectUser(t, pool, store, "owner@example.test")
	connected := connectGitHub(t, g, store, u.ID, sessionID, float64(12345), "octocat")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_hash = NULL, password_changed_at = NULL WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DisconnectConnectedAccount(t.Context(), u.ID, connected.IdentityID, sessionID); !errors.Is(err, ErrLastSignInWay) {
		t.Fatalf("disconnect the last way in err = %v, want ErrLastSignInWay", err)
	}
}
