package httpapi_test

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func userIDByEmail(t *testing.T, pool *pgxpool.Pool, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func getBody(t *testing.T, app *fiber.App, path, cookie string, want int) []byte {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodGet, path, cookie, false, "")
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("GET %s = %d %s, want %d", path, resp.StatusCode, body, want)
	}
	return body
}

func TestLoginHistoryFiltersAndTotals(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "me@example.test")
	personWithPassword(t, pool, "other@example.test")
	cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value
	me, other := userIDByEmail(t, pool, "me@example.test"), userIDByEmail(t, pool, "other@example.test")
	for _, row := range []struct {
		user   uuid.UUID
		method string
		at     string
	}{
		{me, "password", "2026-03-01T22:30:00Z"},
		{me, "totp", "2026-03-02T09:00:00Z"},
		{other, "password", "2026-03-01T22:30:00Z"},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, method, created_at)
			VALUES (gen_random_uuid(), $1, 'x@example.test', false, $2, $3)`, row.user, row.method, row.at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		query         string
		rows          int
		total, failed int64
	}{
		{"", 3, 3, 2},
		{"?limit=1", 1, 3, 2},
		{"?result=failed", 2, 2, 2},
		{"?result=signed_in", 1, 1, 0},
		{"?result=failed&method=totp", 1, 1, 1},
		// Midnight to midnight in a place two hours ahead of UTC.
		{"?from=" + url.QueryEscape("2026-03-02T00:00:00+02:00") + "&to=" + url.QueryEscape("2026-03-03T00:00:00+02:00"), 2, 2, 2},
		{"?from=2026-03-02T00:00:00Z&to=2026-03-03T00:00:00Z", 1, 1, 1},
		{"?method=passkey", 0, 0, 0},
	} {
		var got struct {
			Data   []auth.LoginHistoryEntry `json:"data"`
			Totals auth.LoginHistoryTotals  `json:"totals"`
		}
		if err := json.Unmarshal(getBody(t, app, "/api/v1/admin/login-history"+tt.query, cookie, http.StatusOK), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Data) != tt.rows || got.Totals.Total != tt.total || got.Totals.Failed != tt.failed || got.Totals.SignedIn != tt.total-tt.failed {
			t.Errorf("%q: %d rows, totals %+v; want %d rows, %d in all, %d failed", tt.query, len(got.Data), got.Totals, tt.rows, tt.total, tt.failed)
		}
	}
	for _, query := range []string{"?result=maybe", "?method=magic", "?from=yesterday", "?to=2026-03-01"} {
		getBody(t, app, "/api/v1/admin/login-history"+query, cookie, http.StatusBadRequest)
		getBody(t, app, "/api/v1/admin/login-history/export"+query, cookie, http.StatusBadRequest)
	}
}

func TestLoginHistoryIncludesProviderKey(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "me@example.test")
	cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value
	entryID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, method, provider_key, provider_name, created_at)
		VALUES ($1, $2, 'me@example.test', true, 'oidc', 'team', 'Team IdP', now() + interval '1 minute')`, entryID, userIDByEmail(t, pool, "me@example.test")); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Data []struct {
			ID           string `json:"id"`
			Method       string `json:"method"`
			ProviderKey  string `json:"provider_key"`
			ProviderName string `json:"provider_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(getBody(t, app, "/api/v1/admin/login-history", cookie, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) == 0 || got.Data[0].ID != entryID.String() || got.Data[0].Method != "oidc" || got.Data[0].ProviderKey != "team" || got.Data[0].ProviderName != "Team IdP" {
		t.Fatalf("first login history row = %+v, want the oidc row with provider team/Team IdP", got.Data)
	}
}

func TestLoginHistoryExportIncludesProviderKey(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "me@example.test")
	cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value
	if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, method, provider_key, provider_name, created_at)
		VALUES (gen_random_uuid(), $1, 'me@example.test', true, 'oidc', 'team', 'Team IdP', now() + interval '1 minute')`, userIDByEmail(t, pool, "me@example.test")); err != nil {
		t.Fatal(err)
	}

	rows, err := csv.NewReader(strings.NewReader(string(getBody(t, app, "/api/v1/admin/login-history/export", cookie, http.StatusOK)))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 2 || !slices.Equal(rows[0], []string{"time", "result", "method", "device", "ip_address", "user_agent", "provider_key", "provider_name"}) {
		t.Fatalf("export header = %q, want the provider columns after the existing columns", rows)
	}
	if rows[1][2] != "oidc" || rows[1][6] != "team" || rows[1][7] != "Team IdP" {
		t.Errorf("first export row = %q, want method oidc and provider team/Team IdP", rows[1])
	}
}

func TestLoginHistoryExport(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "me@example.test")
	personWithPassword(t, pool, "other@example.test")
	cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value

	formula := `=HYPERLINK("http://example.test","open")`
	// A spreadsheet set to semicolons starts a new cell after each one.
	afterSemicolon := `Mozilla/5.0; =1+1`
	// It takes the quote as the start of that cell and drops it.
	behindQuote := `Mozilla/5.0 (X;"=1+1;x)`
	for _, agent := range []string{behindQuote, afterSemicolon, formula} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/session", strings.NewReader(`{"email":"me@example.test","password":"nope"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("User-Agent", agent)
		if resp, err := app.Test(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failed sign-in = %v, %v", resp, err)
		}
	}
	if resp := login(t, app, "other@example.test", "nope"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other's failed sign-in = %d", resp.StatusCode)
	}

	resp := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/login-history/export?result=failed", cookie, false, "")
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || ct != "text/csv; charset=utf-8" ||
		resp.Header.Get("Content-Disposition") != `attachment; filename="login-history.csv"` || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("export = %d %v", resp.StatusCode, resp.Header)
	}
	rows, err := csv.NewReader(resp.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || !slices.Equal(rows[0], []string{"time", "result", "method", "device", "ip_address", "user_agent", "provider_key", "provider_name"}) {
		t.Fatalf("export rows = %q, want the header and my three failures", rows)
	}
	if got := rows[1]; got[1] != "failed" || got[2] != "password" || got[5] != "'"+formula {
		t.Errorf("row = %q, want the user agent kept as text", got)
	}
	if got := rows[2][5]; got != "Mozilla/5.0; '=1+1" {
		t.Errorf("user agent = %q, want the part after the semicolon kept as text", got)
	}
	if got := rows[3][5]; got != `Mozilla/5.0 (X;"'=1+1;x)` {
		t.Errorf("user agent = %q, want the part after the quote kept as text", got)
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, created_at)
		SELECT gen_random_uuid(), $1, 'me@example.test', false, now() - make_interval(secs => n)
		FROM generate_series(1, $2::int) n`, userIDByEmail(t, pool, "me@example.test"), auth.LoginHistoryExportLimit); err != nil {
		t.Fatal(err)
	}
	rows, err = csv.NewReader(strings.NewReader(string(getBody(t, app, "/api/v1/admin/login-history/export", cookie, http.StatusOK)))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows)-1 != auth.LoginHistoryExportLimit {
		t.Errorf("a full export has %d rows, want the limit of %d", len(rows)-1, auth.LoginHistoryExportLimit)
	}
}

func addSignInAlert(t *testing.T, pool *pgxpool.Pool, user uuid.UUID) string {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO sign_in_alerts (id, user_id, first_failed_at, last_failed_at)
		VALUES ($1, $2, now(), now())`, id, user); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func TestSignInAlertRoutes(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "me@example.test")
	personWithPassword(t, pool, "other@example.test")
	cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value
	me := userIDByEmail(t, pool, "me@example.test")
	mine := addSignInAlert(t, pool, me)
	theirs := addSignInAlert(t, pool, userIDByEmail(t, pool, "other@example.test"))

	const alerts = "/api/v1/admin/login-history/alerts"
	listed := func() []string {
		t.Helper()
		var got struct {
			Data []auth.SignInAlert `json:"data"`
		}
		if err := json.Unmarshal(getBody(t, app, alerts, cookie, http.StatusOK), &got); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(got.Data))
		for _, a := range got.Data {
			ids = append(ids, a.ID.String())
		}
		return ids
	}
	if got := listed(); !slices.Equal(got, []string{mine}) {
		t.Fatalf("alerts = %v, want only mine, %s", got, mine)
	}

	store := auth.NewStore(pool)
	whole, _, err := store.CreateToken(t.Context(), me, "whole", nil)
	if err != nil {
		t.Fatal(err)
	}
	scoped, _, err := store.IssueToken(t.Context(), me, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapEntriesRead)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/admin/login-history", "/api/v1/admin/login-history/export", alerts} {
		if status, body := request(t, app, http.MethodGet, path, scoped, ""); status != http.StatusForbidden {
			t.Errorf("scoped token GET %s = %d %s, want 403", path, status, body)
		}
	}
	for name, token := range map[string]string{"scoped": scoped, "whole": whole} {
		if status, body := request(t, app, http.MethodPost, alerts+"/"+mine+"/dismiss", token, ""); status != http.StatusForbidden {
			t.Errorf("%s token dismissal = %d %s, want 403", name, status, body)
		}
	}

	dismiss := func(id string, csrf bool) int {
		t.Helper()
		return cookieRequest(t, app, http.MethodPost, alerts+"/"+id+"/dismiss", cookie, csrf, "").StatusCode
	}
	if got := dismiss(mine, false); got != http.StatusForbidden {
		t.Errorf("dismissal without the CSRF header = %d, want 403", got)
	}
	if got := dismiss(theirs, true); got != http.StatusNotFound {
		t.Errorf("dismissal of someone else's alert = %d, want 404", got)
	}
	if got := listed(); len(got) != 1 {
		t.Fatalf("a refused dismissal removed the alert: %v", got)
	}
	if got := dismiss(mine, true); got != http.StatusNoContent {
		t.Fatalf("dismissal = %d, want 204", got)
	}
	if got := listed(); len(got) != 0 {
		t.Errorf("alerts after the dismissal = %v, want none", got)
	}
}

func TestDismissAlertRefusedWhileViewingAs(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "admin@example.test")
	personWithPassword(t, pool, "editor@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	editor := userIDByEmail(t, pool, "editor@example.test")
	alert := addSignInAlert(t, pool, editor)
	cookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+editor.String()+"/impersonate", cookie, true, `{"reason":"check"}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("view as = %d, want 201", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/login-history/alerts/"+alert+"/dismiss", cookie, true, ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("dismissal while viewing as the user = %d, want 403", r.StatusCode)
	}
}

// Six failures raise an alert for the account that exists. The answers must
// stay the same as for an email without one.
func TestSignInAlertDoesNotShowOnTheSignInPage(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Auth.SetSignInAlertJobs(testdb.Jobs(t, d.Pool)) })
	personWithPassword(t, pool, "known@example.test")
	addSignInAlert(t, pool, userIDByEmail(t, pool, "known@example.test"))
	for i := range 6 {
		var answers [2]string
		for j, email := range []string{"known@example.test", "nobody@example.test"} {
			resp := login(t, app, email, "nope")
			var problem map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
				t.Fatal(err)
			}
			delete(problem, "instance")
			delete(problem, "request_id")
			body, err := json.Marshal(problem)
			if err != nil {
				t.Fatal(err)
			}
			answers[j] = resp.Status + " " + string(body) + " " + strings.Join(resp.Header.Values("Set-Cookie"), ",")
		}
		if answers[0] != answers[1] {
			t.Fatalf("attempt %d: known email got %s, unknown got %s", i+1, answers[0], answers[1])
		}
	}
}

func TestKeepSignedInOverHTTP(t *testing.T) {
	keepSignedInOverHTTP(t, 90*24*time.Hour, func(*testing.T, *fiber.App) {})
}

// A choice sent by hand is ignored rather than refused: a sign-in page opened
// before the switch was turned off still works.
func TestKeepSignedInIsIgnoredWhileOff(t *testing.T) {
	keepSignedInOverHTTP(t, 24*time.Hour, func(t *testing.T, app *fiber.App) {
		status, body := request(t, app, http.MethodPut, "/api/v1/admin/security/session-policy", adminToken,
			`{"idle_timeout_seconds":7200,"absolute_lifetime_seconds":86400,"allow_keep_signed_in":false}`)
		if status != http.StatusOK {
			t.Fatalf("turn the switch off = %d %s, want 200", status, body)
		}
	})
}

// keepSignedInOverHTTP signs in each way, without the choice and with it, and
// checks that the choice gives a session that lasts for chosen.
func keepSignedInOverHTTP(t *testing.T, chosen time.Duration, prepare func(*testing.T, *fiber.App)) {
	wantKept := chosen > 24*time.Hour
	t.Run("password", func(t *testing.T) {
		app, pool := newApp(t)
		prepare(t, app)
		personWithPassword(t, pool, "me@example.test")
		for body, want := range map[string]time.Duration{
			`{"email":"me@example.test","password":"` + sessionPassword + `"}`:                        24 * time.Hour,
			`{"email":"me@example.test","password":"` + sessionPassword + `","keep_signed_in":false}`: 24 * time.Hour,
			`{"email":"me@example.test","password":"` + sessionPassword + `","keep_signed_in":true}`:  chosen,
		} {
			resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", true, body)
			c := sessionCookie(t, resp)
			wantIn(t, body, c.Expires, want)
			assertSessionEnds(t, app, c.Value, map[bool]time.Duration{false: 2 * time.Hour, true: 30 * 24 * time.Hour}[want > 24*time.Hour])
		}
		var sessions struct {
			Data []auth.SessionInfo `json:"data"`
		}
		c := sessionCookie(t, login(t, app, "me@example.test", sessionPassword))
		if err := json.Unmarshal(getBody(t, app, "/api/v1/admin/sessions", c.Value, http.StatusOK), &sessions); err != nil {
			t.Fatal(err)
		}
		var kept int
		for _, s := range sessions.Data {
			if s.Method != "password" {
				t.Errorf("session method = %q, want password", s.Method)
			}
			if s.KeepSignedIn {
				kept++
			}
		}
		if len(sessions.Data) != 4 || (kept == 1) != wantKept || kept > 1 {
			t.Errorf("%d sessions with %d kept, want 4 with one kept: %v", len(sessions.Data), kept, wantKept)
		}
	})
	t.Run("two-step", func(t *testing.T) {
		app, pool := passkeyApp(t)
		prepare(t, app)
		personWithPassword(t, pool, "me@example.test")
		store := auth.NewStore(pool)
		if err := store.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
		enrollment, err := store.StartTwoFactorEnrollment(t.Context(), userIDByEmail(t, pool, "me@example.test"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true`); err != nil {
			t.Fatal(err)
		}
		for i, tt := range []struct {
			extra string
			want  time.Duration
		}{{"", 24 * time.Hour}, {`,"keep_signed_in":true`, chosen}} {
			resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", true,
				`{"email":"me@example.test","password":"`+sessionPassword+`"`+tt.extra+`}`)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("password step = %d, want 202", resp.StatusCode)
			}
			resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", sessionCookie(t, resp).Value, true,
				`{"recovery_code":"`+enrollment.RecoveryCodes[i]+`"`+tt.extra+`}`)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("code step = %d, want 200", resp.StatusCode)
			}
			wantIn(t, "two-step "+tt.extra, sessionCookie(t, resp).Expires, tt.want)
		}
	})
	t.Run("passkey", func(t *testing.T) {
		app, pool := passkeyApp(t)
		prepare(t, app)
		personWithPassword(t, pool, "me@example.test")
		cookie := sessionCookie(t, login(t, app, "me@example.test", sessionPassword)).Value
		registered := registerPasskeyForTest(t, app, cookie, "Key")
		for i, tt := range []struct {
			extra string
			want  time.Duration
		}{{"", 24 * time.Hour}, {`"keep_signed_in":true,`, chosen}} {
			registered.credential.counter = uint32(i + 1)
			assertion := createTestAssertion(t, registered.credential, passkeyLoginChallenge(t, app), registered.handle)
			resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, "{"+tt.extra+strings.TrimPrefix(assertion, "{"))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("passkey sign-in = %d, want 200", resp.StatusCode)
			}
			wantIn(t, "passkey "+tt.extra, sessionCookie(t, resp).Expires, tt.want)
		}
	})
	t.Run("single sign-on", func(t *testing.T) {
		app, p := oidcApp(t)
		prepare(t, app)
		for i, tt := range []struct {
			query string
			want  time.Duration
		}{{"", 24 * time.Hour}, {"?keep_signed_in=true", chosen}} {
			resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start"+tt.query)
			authURL := resp.Header.Get("Location")
			started, err := url.Parse(authURL)
			if err != nil {
				t.Fatal(err)
			}
			code := "code-" + string(rune('a'+i))
			p.Issue(authURL, code, nil)
			resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code="+code+"&state="+url.QueryEscape(started.Query().Get("state")),
				&http.Cookie{Name: auth.OIDCBindingCookieName, Value: responseCookie(resp, auth.OIDCBindingCookieName).Value})
			c := responseCookie(resp, auth.SessionCookieName)
			if c == nil {
				t.Fatalf("callback = %d %s, want a session", resp.StatusCode, resp.Header.Get("Location"))
			}
			wantIn(t, "single sign-on "+tt.query, c.Expires, tt.want)
		}
	})
}

// The choice on the second-step screen replaces the one the first step stored,
// so switching from a passkey to a recovery code keeps it.
func TestKeepSignedInChosenAtTheSecondStep(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "me@example.test")
	store := auth.NewStore(pool)
	if err := store.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
		t.Fatal(err)
	}
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), userIDByEmail(t, pool, "me@example.test"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true`); err != nil {
		t.Fatal(err)
	}
	for i, tt := range []struct {
		first, second bool
		want          time.Duration
	}{
		{false, true, 90 * 24 * time.Hour},
		{true, false, 24 * time.Hour},
	} {
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", true,
			fmt.Sprintf(`{"email":"me@example.test","password":%q,"keep_signed_in":%t}`, sessionPassword, tt.first))
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("password step = %d, want 202", resp.StatusCode)
		}
		resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", sessionCookie(t, resp).Value, true,
			fmt.Sprintf(`{"recovery_code":%q,"keep_signed_in":%t}`, enrollment.RecoveryCodes[i], tt.second))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("code step = %d, want 200", resp.StatusCode)
		}
		wantIn(t, fmt.Sprintf("first %t, second %t", tt.first, tt.second), sessionCookie(t, resp).Expires, tt.want)
	}
}

// A link on another site, or in a mail, must not choose for the person who
// A link on another site, or in a mail, must not choose for the person who
// follows it.
func TestSingleSignOnLinkCannotKeepSomeoneSignedIn(t *testing.T) {
	app, p := oidcApp(t)
	for site, want := range map[string]time.Duration{
		"same-origin": 90 * 24 * time.Hour,
		"same-site":   24 * time.Hour,
		"cross-site":  24 * time.Hour,
		"none":        24 * time.Hour,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/session/oidc/start?keep_signed_in=true", nil)
		req.Header.Set("Sec-Fetch-Site", site)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		authURL := resp.Header.Get("Location")
		started, err := url.Parse(authURL)
		if err != nil {
			t.Fatal(err)
		}
		p.Issue(authURL, "code-"+site, nil)
		resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code=code-"+site+"&state="+url.QueryEscape(started.Query().Get("state")),
			&http.Cookie{Name: auth.OIDCBindingCookieName, Value: responseCookie(resp, auth.OIDCBindingCookieName).Value})
		c := responseCookie(resp, auth.SessionCookieName)
		if c == nil {
			t.Fatalf("%s: callback = %d %s, want a session", site, resp.StatusCode, resp.Header.Get("Location"))
		}
		wantIn(t, "a sign-in started "+site, c.Expires, want)
	}
}

func wantIn(t *testing.T, what string, got time.Time, want time.Duration) {
	t.Helper()
	if d := time.Until(got) - want; d < -time.Minute || d > time.Minute {
		t.Errorf("%s: ends in %s, want about %s", what, time.Until(got).Round(time.Minute), want)
	}
}

// assertSessionEnds checks both answers the admin's sign-out warning reads.
func assertSessionEnds(t *testing.T, app *fiber.App, cookie string, want time.Duration) {
	t.Helper()
	var session struct {
		Data struct {
			SessionExpiresAt time.Time `json:"session_expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(getBody(t, app, "/api/v1/admin/session", cookie, http.StatusOK), &session); err != nil {
		t.Fatal(err)
	}
	wantIn(t, "GET /session", session.Data.SessionExpiresAt, want)
	var expiry struct {
		Data struct {
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(getBody(t, app, "/api/v1/admin/session/expiry", cookie, http.StatusOK), &expiry); err != nil {
		t.Fatal(err)
	}
	wantIn(t, "GET /session/expiry", expiry.Data.ExpiresAt, want)
}
