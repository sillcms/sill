package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/importer"
	"gocms/api/internal/storage"
)

type protectedAction struct {
	name         string
	method       string
	prepare      func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction
	normalStatus int
}

type preparedAction struct {
	path        string
	body        string
	form        bool
	idempotency string
	headers     map[string]string
	unchanged   func() bool
}

func sendProtected(t *testing.T, app *fiber.App, cookie *http.Cookie, in preparedAction, method string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, in.path, strings.NewReader(in.body))
	if in.form {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(auth.CSRFHeader, "1")
	if in.idempotency != "" {
		req.Header.Set("Idempotency-Key", in.idempotency)
	}
	for name, value := range in.headers {
		req.Header.Set(name, value)
	}
	req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, in.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(out)
}

func trustEveryProxy(d *httpapi.Deps) {
	_, every, err := net.ParseCIDR("0.0.0.0/32")
	if err != nil {
		panic(err)
	}
	d.PasskeysEnabled = true
	d.TrustedProxies = []*net.IPNet{every}
}

func trustedAdmin(t *testing.T, app *fiber.App, pool *pgxpool.Pool, store *auth.Store) (*http.Cookie, string, uuid.UUID) {
	t.Helper()
	cookie, secret, id, _, _ := trustedAdminAccount(t, app, pool, store)
	return cookie, secret, id
}

func trustedAdminAccount(t *testing.T, app *fiber.App, pool *pgxpool.Pool, store *auth.Store) (cookie *http.Cookie, secret string, id uuid.UUID, email string, trust *http.Cookie) {
	t.Helper()
	email, codes, secret := twoStepUser(t, app, store)
	cookie, trust = signInTrustingFromAnotherAddress(t, app, email, codes[0])
	if trust == nil {
		t.Fatal("no trusted-browser cookie")
	}
	if err := pool.QueryRow(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = $1 RETURNING id`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return cookie, secret, id, email, trust
}

// signInRequest posts to a sign-in route behind a test proxy with a client
// address of the email's own bytes, so a table of sign-ins does not spend the
// one per-IP sign-in allowance that production traffic shares.
func signInRequest(t *testing.T, app *fiber.App, email, path, body string, cookie *http.Cookie) (*http.Response, string) {
	t.Helper()
	sum := sha256.Sum256([]byte(email))
	address := fmt.Sprintf("198.%d.%d.%d", sum[0], sum[1], sum[2])
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.RemoteAddr = address + ":1234"
	req.Header.Set("X-Forwarded-For", address)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(out)
}

// signInTrustingFromAnotherAddress trusts a browser and signs in through it.
func signInTrustingFromAnotherAddress(t *testing.T, app *fiber.App, email, code string) (session, trust *http.Cookie) {
	t.Helper()
	send := func(path, body string, cookie *http.Cookie) (*http.Response, string) {
		t.Helper()
		return signInRequest(t, app, email, path, body, cookie)
	}
	resp, body := send("/api/v1/admin/session", `{"email":"`+email+`","password":"`+sessionPassword+`"}`, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("password step = %d %s, want 202", resp.StatusCode, body)
	}
	resp, body = send("/api/v1/admin/session/two-factor", `{"recovery_code":"`+code+`","trust_browser":true}`, sessionCookie(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second step = %d %s, want 200", resp.StatusCode, body)
	}
	trust = responseCookie(resp, trustCookieName)
	resp, body = send("/api/v1/admin/session", `{"email":"`+email+`","password":"`+sessionPassword+`"}`, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trusted sign-in = %d %s, want 200", resp.StatusCode, body)
	}
	return sessionCookie(t, resp), trust
}

func scalarString(t *testing.T, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	var out string
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func secondStepProtectedActions() []protectedAction {
	return []protectedAction{
		{
			name: "create API token", method: http.MethodPost, normalStatus: http.StatusCreated,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				name := "proof-table-" + uuid.NewString()
				return preparedAction{
					path: "/api/v1/admin/tokens", body: `{"name":"` + name + `"}`, idempotency: "proof-table-" + uuid.NewString(),
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM api_tokens WHERE name = $1`, name) == 0 &&
							countRows(t, pool, `SELECT count(*) FROM idempotency_keys`) == 0
					},
				}
			},
		},
		{
			name: "rotate API token", method: http.MethodPost, normalStatus: http.StatusCreated,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				store := auth.NewStore(pool)
				_, tok, err := store.IssueToken(t.Context(), actorID, auth.Credential{}, auth.NewToken{Name: "rotate-proof"})
				if err != nil {
					t.Fatal(err)
				}
				before := scalarString(t, pool, `SELECT encode(token_hash, 'hex') FROM api_tokens WHERE id = $1`, tok.ID)
				return preparedAction{
					path: "/api/v1/admin/tokens/" + tok.ID.String() + "/rotate", body: `{}`, idempotency: "proof-table-" + uuid.NewString(),
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce((SELECT encode(token_hash, 'hex') FROM api_tokens WHERE id = $1), 'missing')`, tok.ID) == before &&
							countRows(t, pool, `SELECT count(*) FROM idempotency_keys`) == 0
					},
				}
			},
		},
		{
			name: "allow OAuth consent", method: http.MethodPost, normalStatus: http.StatusSeeOther,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				clientID := "proof-" + uuid.NewString()
				redirectURI := "https://agent.example/callback"
				if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Proof Client', $2)`, clientID, []string{redirectURI}); err != nil {
					t.Fatal(err)
				}
				challenge := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
				query := url.Values{
					"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
					"scope": {string(auth.CapEntriesRead)}, "state": {"request-state"},
					"code_challenge": {challenge}, "code_challenge_method": {"S256"},
				}
				req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
				req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
				resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				page, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("GET consent = %d %s, %v", resp.StatusCode, page, err)
				}
				marker := `name="csrf_token" value="`
				start := strings.Index(string(page), marker)
				if start == -1 {
					t.Fatalf("consent page has no csrf token: %s", page)
				}
				start += len(marker)
				end := strings.Index(string(page)[start:], `"`)
				csrf := string(page)[start : start+end]
				form := url.Values{
					"client_id": {clientID}, "redirect_uri": {redirectURI}, "scope": {string(auth.CapEntriesRead)},
					"state": {"request-state"}, "code_challenge": {challenge}, "csrf_token": {csrf}, "decision": {"allow"},
				}
				statesBefore := countRows(t, pool, `SELECT count(*) FROM oauth_authorization_states WHERE client_id = $1`, clientID)
				return preparedAction{
					path: "/oauth/authorize", body: form.Encode(), form: true,
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM oauth_authorization_codes WHERE client_id = $1`, clientID) == 0 &&
							countRows(t, pool, `SELECT count(*) FROM oauth_authorization_states WHERE client_id = $1`, clientID) == statesBefore
					},
				}
			},
		},
		{
			name: "change password", method: http.MethodPut, normalStatus: http.StatusNoContent,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				before := scalarString(t, pool, `SELECT password_hash FROM users WHERE id = $1`, actorID)
				return preparedAction{
					path: "/api/v1/admin/session/password", body: `{"current_password":"` + sessionPassword + `","new_password":"a different long password"}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT password_hash FROM users WHERE id = $1`, actorID) == before
					},
				}
			},
		},
		{
			name: "change email", method: http.MethodPost, normalStatus: http.StatusAccepted,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				return preparedAction{
					path: "/api/v1/admin/session/email-change", body: `{"new_email":"proof-` + uuid.NewString() + `@example.test","current_password":"` + sessionPassword + `"}`,
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM email_changes WHERE user_id = $1`, actorID) == 0
					},
				}
			},
		},
		{
			name: "delete own account", method: http.MethodDelete, normalStatus: http.StatusNoContent,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				return preparedAction{
					path: "/api/v1/admin/session/account", body: `{"current_password":"` + sessionPassword + `"}`,
					unchanged: func() bool { return countRows(t, pool, `SELECT count(*) FROM users WHERE id = $1`, actorID) == 1 },
				}
			},
		},
		{
			name: "reset two-step verification", method: http.MethodDelete, normalStatus: http.StatusNoContent,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				store := auth.NewStore(pool)
				if err := store.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
					t.Fatal(err)
				}
				targetEmail, _, _ := twoStepUser(t, app, store)
				target := scalarString(t, pool, `SELECT id::text FROM users WHERE email = $1`, targetEmail)
				return preparedAction{
					path: "/api/v1/admin/users/" + target + "/two-factor", body: `{"password":"` + sessionPassword + `"}`,
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM user_totp WHERE user_id = $1::uuid`, target) == 1
					},
				}
			},
		},
		{
			name: "send another user's password reset", method: http.MethodPost, normalStatus: http.StatusAccepted,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				target := testdbUser(t, pool)
				return preparedAction{
					path: "/api/v1/admin/users/" + target + "/password-reset", body: `{}`,
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'password_reset_mail' AND args->>'user_id' = $1`, target) == 0
					},
				}
			},
		},
		{
			name: "save two-step rules", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				before := scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM two_factor_policy WHERE id = true), 'missing')`)
				return preparedAction{
					path: "/api/v1/admin/security/two-factor-policy", body: `{"required_roles":[],"grace_days":0,"allowed_methods":["totp"],"allow_trusted_browsers":true}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM two_factor_policy WHERE id = true), 'missing')`) == before
					},
				}
			},
		},
		{
			name: "save session rules", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				before := scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM session_policy WHERE id = true), 'missing')`)
				return preparedAction{
					path: "/api/v1/admin/security/session-policy", body: `{"idle_timeout_seconds":7200,"absolute_lifetime_seconds":86400,"allow_keep_signed_in":true}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM session_policy WHERE id = true), 'missing')`) == before
					},
				}
			},
		},
		{
			name: "save single sign-on rules", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				before := scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM oidc_policy WHERE id = true), 'missing')`)
				return preparedAction{
					path: "/api/v1/admin/security/oidc-policy", body: `{"allowed_domains":[],"default_role":"contributor","invite_only":true,"link_verified_email":false}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM oidc_policy WHERE id = true), 'missing')`) == before
					},
				}
			},
		},
		{
			name: "save password rules", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				before := scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM password_policy WHERE id = true), 'missing')`)
				return preparedAction{
					path: "/api/v1/admin/security/password-policy", body: `{"min_length":12,"breach_check":false,"block_site_name":false,"lockout_attempts":5,"lockout_minutes":15,"change_every_days":0}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce((SELECT updated_at::text FROM password_policy WHERE id = true), 'missing')`) == before
					},
				}
			},
		},
		{
			name: "create user", method: http.MethodPost, normalStatus: http.StatusCreated,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				email := "created-" + uuid.NewString() + "@example.test"
				return preparedAction{
					path: "/api/v1/admin/users", body: `{"email":"` + email + `","name":"Created Person","role":"editor"}`, idempotency: "proof-table-" + uuid.NewString(),
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM users WHERE email = $1`, email) == 0 &&
							countRows(t, pool, `SELECT count(*) FROM idempotency_keys`) == 0
					},
				}
			},
		},
		{
			name: "invite user", method: http.MethodPost, normalStatus: http.StatusCreated,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				email := "invited-" + uuid.NewString() + "@example.test"
				return preparedAction{
					path: "/api/v1/admin/invites", body: `{"email":"` + email + `","role":"editor","send_email":false}`,
					unchanged: func() bool {
						return countRows(t, pool, `SELECT count(*) FROM user_invites WHERE email = $1`, email) == 0
					},
				}
			},
		},
		{
			name: "resend invite", method: http.MethodPost, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				store := auth.NewStore(pool)
				off := false
				inv, _, err := store.CreateInvite(t.Context(), actorID, auth.InviteInput{Email: "resend-" + uuid.NewString() + "@example.test", Role: "editor", SendEmail: &off})
				if err != nil {
					t.Fatal(err)
				}
				before := scalarString(t, pool, `SELECT coalesce(encode(token_hash, 'hex'), 'none') FROM user_invites WHERE id = $1`, inv.ID)
				return preparedAction{
					path: "/api/v1/admin/invites/" + inv.ID.String() + "/resend", body: `{}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce(encode(token_hash, 'hex'), 'none') FROM user_invites WHERE id = $1`, inv.ID) == before
					},
				}
			},
		},
		{
			name: "renew invite link", method: http.MethodPost, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				store := auth.NewStore(pool)
				off := false
				inv, _, err := store.CreateInvite(t.Context(), actorID, auth.InviteInput{Email: "renew-" + uuid.NewString() + "@example.test", Role: "editor", SendEmail: &off})
				if err != nil {
					t.Fatal(err)
				}
				before := scalarString(t, pool, `SELECT coalesce(encode(token_hash, 'hex'), 'none') FROM user_invites WHERE id = $1`, inv.ID)
				return preparedAction{
					path: "/api/v1/admin/invites/" + inv.ID.String() + "/link", body: `{}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT coalesce(encode(token_hash, 'hex'), 'none') FROM user_invites WHERE id = $1`, inv.ID) == before
					},
				}
			},
		},
		{
			name: "change user role", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				target := testdbUser(t, pool)
				return preparedAction{
					path: "/api/v1/admin/users/" + target + "/role", body: `{"role":"author"}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT role FROM users WHERE id = $1::uuid`, target) == "editor"
					},
				}
			},
		},
		{
			name: "change user publishing", method: http.MethodPatch, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				target := testdbUser(t, pool)
				return preparedAction{
					path: "/api/v1/admin/users/" + target, body: `{"can_publish":false}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT can_publish::text FROM users WHERE id = $1::uuid`, target) == "true"
					},
				}
			},
		},
		{
			name: "reactivate user", method: http.MethodPost, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				target := testdbUser(t, pool)
				store := auth.NewStore(pool)
				if _, err := store.DeactivateUser(t.Context(), uuid.MustParse(target)); err != nil {
					t.Fatal(err)
				}
				return preparedAction{
					path: "/api/v1/admin/users/" + target + "/reactivate", body: `{}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT (deactivated_at IS NOT NULL)::text FROM users WHERE id = $1::uuid`, target) == "true"
					},
				}
			},
		},
		{
			name: "create role", method: http.MethodPost, normalStatus: http.StatusCreated,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				label := "Role " + uuid.NewString()[:8]
				return preparedAction{
					path: rolesPath, body: `{"label":"` + label + `","capabilities":["menus:manage"]}`,
					unchanged: func() bool { return countRows(t, pool, `SELECT count(*) FROM roles WHERE label = $1`, label) == 0 },
				}
			},
		},
		{
			name: "change what a role may do", method: http.MethodPut, normalStatus: http.StatusOK,
			prepare: func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, actorID uuid.UUID, cookie *http.Cookie) preparedAction {
				label := "Role " + uuid.NewString()[:8]
				admin := &auth.User{ID: actorID, Role: auth.RoleAdministrator}
				role, err := auth.NewStore(pool).CreateRole(t.Context(), admin, auth.RoleInput{Label: label, Capabilities: []auth.Capability{}}, "")
				if err != nil {
					t.Fatal(err)
				}
				before := scalarString(t, pool, `SELECT updated_at::text FROM roles WHERE label = $1`, label)
				return preparedAction{
					path: rolesPath + "/" + string(role.Key), body: `{"label":"` + label + `","capabilities":["menus:manage"]}`,
					unchanged: func() bool {
						return scalarString(t, pool, `SELECT updated_at::text FROM roles WHERE label = $1`, label) == before
					},
				}
			},
		},
	}
}

func testdbUser(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	store := auth.NewStore(pool)
	u, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Target", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID.String()
}

func assertSecondStepProblem(t *testing.T, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, `"code":"second_step_required"`) {
		t.Errorf("protected action = %d, want 403 second_step_required", resp.StatusCode)
	}
}

func TestTrustedBrowserNeedsSecondStepForLastingAccess(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	for _, tt := range secondStepProtectedActions() {
		t.Run(tt.name, func(t *testing.T) {
			cookie, _, actorID := trustedAdmin(t, app, pool, store)
			in := tt.prepare(t, app, pool, actorID, cookie)
			resp, body := sendProtected(t, app, cookie, in, tt.method)
			assertSecondStepProblem(t, resp, body)
			if !in.unchanged() {
				t.Errorf("%s wrote despite the missing proof", tt.name)
			}
		})
	}
}

func TestOrdinarySessionsKeepLastingAccessActions(t *testing.T) {
	app, pool, _ := twoStepApp(t, trustEveryProxy)
	for _, tt := range secondStepProtectedActions() {
		t.Run(tt.name, func(t *testing.T) {
			email := "ordinary-" + uuid.NewString() + "@example.test"
			personWithPassword(t, pool, email)
			actorID := uuid.MustParse(scalarString(t, pool, `UPDATE users SET role = 'administrator' WHERE email = $1 RETURNING id::text`, email))
			signedIn, out := signInRequest(t, app, email, "/api/v1/admin/session", `{"email":"`+email+`","password":"`+sessionPassword+`"}`, nil)
			if signedIn.StatusCode != http.StatusOK {
				t.Fatalf("sign-in = %d %s, want 200", signedIn.StatusCode, out)
			}
			cookie := sessionCookie(t, signedIn)
			in := tt.prepare(t, app, pool, actorID, cookie)
			resp, body := sendProtected(t, app, cookie, in, tt.method)
			if resp.StatusCode != tt.normalStatus || strings.Contains(body, `"code":"second_step_required"`) {
				t.Errorf("%s = %d %s, want %d without second_step_required", tt.name, resp.StatusCode, body, tt.normalStatus)
			}
		})
	}
}

func TestSecondStepSignInsAndAPITokensAreNotAsked(t *testing.T) {
	app, pool, store := twoStepApp(t)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes, _ := twoStepUser(t, app, store)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("password step = %d %s, want 202", resp.StatusCode, body)
	}
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", `{"recovery_code":"`+codes[0]+`"}`, sessionCookie(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second step = %d %s, want 200", resp.StatusCode, body)
	}
	cookie := sessionCookie(t, resp)
	action := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"signed-in-second-step-` + uuid.NewString() + `"}`}
	resp, body = sendProtected(t, app, cookie, action, http.MethodPost)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create from a second-step sign-in = %d %s, want 201", resp.StatusCode, body)
	}

	status, out := request(t, app, http.MethodPost, "/api/v1/admin/tokens", adminToken, `{"name":"api-token-`+uuid.NewString()+`"}`)
	if status != http.StatusCreated || strings.Contains(string(out), `"code":"second_step_required"`) {
		t.Fatalf("create with an API token = %d %s, want 201", status, out)
	}
}

func TestSessionProofOpensProtectedActionsForTenMinutesOnlyOnThatSession(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _, email, trust := trustedAdminAccount(t, app, pool, store)
	resp, body := passwordSignIn(t, app, email, sessionPassword, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second sign-in on the trusted browser = %d %s, want 200", resp.StatusCode, body)
	}
	otherCookie := sessionCookie(t, resp)
	name := "proofed-" + uuid.NewString()
	create := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"` + name + `"}`, idempotency: "proof-retry-" + uuid.NewString()}

	resp, body = sendProtected(t, app, cookie, create, http.MethodPost)
	assertSecondStepProblem(t, resp, body)
	proofSecondStep(t, app, pool, otherCookie, secret)
	resp, body = sendProtected(t, app, cookie, create, http.MethodPost)
	assertSecondStepProblem(t, resp, body)

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, create, http.MethodPost)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create after proof = %d %s, want 201", resp.StatusCode, body)
	}
	if countRows(t, pool, `SELECT count(*) FROM api_tokens WHERE name = $1`, name) != 1 {
		t.Fatal("the retried create did not write exactly one token")
	}

	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET second_step_at = now() - interval '10 minutes 1 second' WHERE user_id IN (SELECT id FROM users WHERE email LIKE '%@example.test')`); err != nil {
		t.Fatal(err)
	}
	stale := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"stale-` + uuid.NewString() + `"}`}
	resp, body = sendProtected(t, app, cookie, stale, http.MethodPost)
	assertSecondStepProblem(t, resp, body)
}

func TestSessionProofWithPasswordAloneWhenNoSecondMethodRemains(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, _, actorID := trustedAdmin(t, app, pool, store)
	if _, err := pool.Exec(t.Context(), `DELETE FROM user_totp WHERE user_id = $1`, actorID); err != nil {
		t.Fatal(err)
	}
	resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/proof", `{"password":"`+sessionPassword+`"}`, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("password-only proof = %d %s, want 204", resp.StatusCode, body)
	}
	action := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"password-only-proof-` + uuid.NewString() + `"}`}
	resp, body = sendProtected(t, app, cookie, action, http.MethodPost)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create after the password-only proof = %d %s, want 201", resp.StatusCode, body)
	}
}

func TestSecondStepProofEndsWithSignOutPasswordChangeAndTrust(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)

	t.Run("sign out", func(t *testing.T) {
		cookie, secret, _ := trustedAdmin(t, app, pool, store)
		proofSecondStep(t, app, pool, cookie, secret)
		if resp, body := browserRequest(t, app, http.MethodDelete, "/api/v1/admin/session", "", cookie); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("sign out = %d %s", resp.StatusCode, body)
		}
		hash := auth.HashToken(cookie.Value)
		if n := countRows(t, pool, `SELECT count(*) FROM admin_sessions WHERE token_hash = $1`, hash[:]); n != 0 {
			t.Errorf("the signed-out session still exists")
		}
	})

	t.Run("password change", func(t *testing.T) {
		cookie, secret, _ := trustedAdmin(t, app, pool, store)
		proofSecondStep(t, app, pool, cookie, secret)
		change := preparedAction{path: "/api/v1/admin/session/password", body: `{"current_password":"` + sessionPassword + `","new_password":"a different long password"}`}
		resp, body := sendProtected(t, app, cookie, change, http.MethodPut)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("password change after proof = %d %s, want 204", resp.StatusCode, body)
		}
		hash := auth.HashToken(cookie.Value)
		if n := countRows(t, pool, `SELECT count(*) FROM admin_sessions WHERE token_hash = $1 AND second_step_at IS NOT NULL`, hash[:]); n != 0 {
			t.Errorf("the proof survived the password change")
		}
	})

	t.Run("password change without a trusted browser left", func(t *testing.T) {
		cookie, secret, _ := trustedAdmin(t, app, pool, store)
		if resp, body := browserRequest(t, app, http.MethodDelete, trustedBrowsersPath, "", cookie); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("end trust = %d %s, want 204", resp.StatusCode, body)
		}
		proofSecondStep(t, app, pool, cookie, secret)
		change := preparedAction{path: "/api/v1/admin/session/password", body: `{"current_password":"` + sessionPassword + `","new_password":"a different long password"}`}
		if resp, body := sendProtected(t, app, cookie, change, http.MethodPut); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("password change after proof = %d %s, want 204", resp.StatusCode, body)
		}
		hash := auth.HashToken(cookie.Value)
		if n := countRows(t, pool, `SELECT count(*) FROM admin_sessions WHERE token_hash = $1 AND second_step_at IS NOT NULL`, hash[:]); n != 0 {
			t.Errorf("the proof survived the password change")
		}
	})

	t.Run("trust expires", func(t *testing.T) {
		cookie, secret, actorID := trustedAdmin(t, app, pool, store)
		proofSecondStep(t, app, pool, cookie, secret)
		hash := auth.HashToken(cookie.Value)
		if _, err := pool.Exec(t.Context(), `UPDATE trusted_browsers SET expires_at = (SELECT second_step_at + interval '1 millisecond' FROM admin_sessions WHERE token_hash = $2) WHERE user_id = $1`, actorID, hash[:]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		action := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"trust-expired-` + uuid.NewString() + `"}`}
		resp, body := sendProtected(t, app, cookie, action, http.MethodPost)
		assertSecondStepProblem(t, resp, body)

		proofSecondStep(t, app, pool, cookie, secret)
		again := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"after-trust-expired-` + uuid.NewString() + `"}`}
		resp, body = sendProtected(t, app, cookie, again, http.MethodPost)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create after a new proof = %d %s, want 201", resp.StatusCode, body)
		}
		if err := auth.NewCleanupWorker(pool, time.Hour, "").Work(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		cleaned := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"after-cleanup-` + uuid.NewString() + `"}`}
		resp, body = sendProtected(t, app, cookie, cleaned, http.MethodPost)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create after the cleanup deleted the expired trust = %d %s, want 201", resp.StatusCode, body)
		}
	})

	t.Run("trust ends", func(t *testing.T) {
		cookie, secret, _ := trustedAdmin(t, app, pool, store)
		proofSecondStep(t, app, pool, cookie, secret)
		if resp, body := browserRequest(t, app, http.MethodDelete, trustedBrowsersPath, "", cookie); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("end trust = %d %s, want 204", resp.StatusCode, body)
		}
		action := preparedAction{path: "/api/v1/admin/tokens", body: `{"name":"trust-ended-` + uuid.NewString() + `"}`}
		resp, body := sendProtected(t, app, cookie, action, http.MethodPost)
		assertSecondStepProblem(t, resp, body)
	})
}

func proofSecondStep(t *testing.T, app *fiber.App, pool *pgxpool.Pool, cookie *http.Cookie, secret string) {
	t.Helper()
	// Enrollment consumes the current authenticator step; the test opens it
	// again so the proof itself is what the request checks.
	hash := auth.HashToken(cookie.Value)
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET last_used_step = NULL
		WHERE user_id = (SELECT user_id FROM admin_sessions WHERE token_hash = $1)`, hash[:]); err != nil {
		t.Fatal(err)
	}
	resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/proof", `{"password":"`+sessionPassword+`","code":"`+testTOTPCode(t, secret)+`"}`, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("proof = %d %s, want 204", resp.StatusCode, body)
	}
}

func TestOAuthConsentExplainsProofAndDenyStillWorks(t *testing.T) {
	app, pool, store := twoStepApp(t, func(d *httpapi.Deps) {
		d.PasskeysEnabled = true
		d.Auth.AdminURL = "https://admin.example.test"
	})
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _ := trustedAdmin(t, app, pool, store)
	clientID := "consent-proof-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Proof Consent', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	challenge := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	query := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
		"scope": {string(auth.CapEntriesRead)}, "state": {"request-state"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	consent := func() (csrf, page string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
		req.AddCookie(cookie)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		page = string(out)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("consent page = %d %s, want 200", resp.StatusCode, page)
		}
		marker := `name="csrf_token" value="`
		start := strings.Index(page, marker)
		if start == -1 {
			t.Fatalf("consent page has no csrf token: %s", page)
		}
		start += len(marker)
		end := strings.Index(page[start:], `"`)
		return page[start : start+end], page
	}
	post := func(csrf, decision string) (*http.Response, string) {
		t.Helper()
		form := url.Values{
			"client_id": {clientID}, "redirect_uri": {redirectURI}, "scope": {string(auth.CapEntriesRead)},
			"state": {"request-state"}, "code_challenge": {challenge}, "csrf_token": {csrf}, "decision": {decision},
		}
		req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(out)
	}

	csrf, page := consent()
	if strings.Contains(page, `value="allow"`) || !strings.Contains(page, "Confirm it") || !strings.Contains(page, "https://admin.example.test/account/security") {
		t.Fatalf("consent page = %s, want the proof explanation and no Allow button", page)
	}
	if !strings.Contains(page, `value="deny"`) {
		t.Fatalf("consent page lost Deny: %s", page)
	}
	resp, body := post(csrf, "deny")
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=access_denied") {
		t.Fatalf("deny without proof = %d %s to %q, want 303 access_denied", resp.StatusCode, body, resp.Header.Get("Location"))
	}

	csrf, _ = consent()
	statesBefore := countRows(t, pool, `SELECT count(*) FROM oauth_authorization_states WHERE client_id = $1`, clientID)
	resp, body = post(csrf, "allow")
	assertSecondStepProblem(t, resp, body)
	if countRows(t, pool, `SELECT count(*) FROM oauth_authorization_states WHERE client_id = $1`, clientID) != statesBefore {
		t.Fatal("the refused allow consumed the one-time consent state")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = post(csrf, "allow")
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "code=") {
		t.Fatalf("the same allow after proof = %d %s to %q, want 303 with a code", resp.StatusCode, body, resp.Header.Get("Location"))
	}
}

// A backup holds everyone's password hashes. The browser follows a link to it,
// so the admin asks GET /session/proof first.
func TestTrustedBrowserNeedsSecondStepToDownloadABackup(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		d.Backups = backups.NewStore(d.Pool, nil, nil, backups.Config{})
	})
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _ := trustedAdmin(t, app, pool, store)
	download := preparedAction{path: "/api/v1/admin/backups/" + uuid.NewString() + "/download"}
	check := preparedAction{path: "/api/v1/admin/session/proof"}
	for _, in := range []preparedAction{download, check} {
		resp, body := sendProtected(t, app, cookie, in, http.MethodGet)
		assertSecondStepProblem(t, resp, body)
	}
	proofSecondStep(t, app, pool, cookie, secret)
	if resp, body := sendProtected(t, app, cookie, check, http.MethodGet); resp.StatusCode != http.StatusNoContent {
		t.Errorf("check after the proof = %d %s, want 204", resp.StatusCode, body)
	}
	if resp, body := sendProtected(t, app, cookie, download, http.MethodGet); resp.StatusCode != http.StatusNotFound {
		t.Errorf("download of an unknown backup after the proof = %d %s, want 404", resp.StatusCode, body)
	}
}

// An import creates an account for each author in the file.
func TestTrustedBrowserNeedsSecondStepToStartAnImport(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, pool, store := twoStepApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(d.Pool), &river.Config{})
		if err != nil {
			t.Fatal(err)
		}
		d.Imports = importer.NewStore(d.Pool, jobs, driver)
	})
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _ := trustedAdmin(t, app, pool, store)
	start := preparedAction{path: scannedAuthorImport(t, app, pool, driver, adminToken), body: `{}`}
	resp, body := sendProtected(t, app, cookie, start, http.MethodPost)
	assertSecondStepProblem(t, resp, body)
	if n := countRows(t, pool, `SELECT count(*) FROM wordpress_import_runs WHERE mode = 'import'`); n != 0 {
		t.Errorf("import runs = %d, want none before the proof", n)
	}
	proofSecondStep(t, app, pool, cookie, secret)
	if resp, body = sendProtected(t, app, cookie, start, http.MethodPost); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start after the proof = %d %s, want 202", resp.StatusCode, body)
	}
}
