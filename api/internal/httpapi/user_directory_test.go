package httpapi_test

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

type directoryPage struct {
	Data  []map[string]any `json:"data"`
	Total int              `json:"total"`
}

func getUsers(t *testing.T, app *fiber.App, token, query string) directoryPage {
	t.Helper()
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/users"+query, token, "")
	if status != http.StatusOK {
		t.Fatalf("GET /users%s = %d %s", query, status, body)
	}
	var page directoryPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	return page
}

func createPage(t *testing.T, app *fiber.App, token, slug string) content.Entry {
	t.Helper()
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		`{"type":"page","slug":"`+slug+`-`+uuid.NewString()[:8]+`","lang":"en","title":"Page"}`)
	if status != http.StatusCreated {
		t.Fatalf("create entry = %d %s", status, raw)
	}
	var out struct {
		Data content.Entry `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode entry: %v", err)
	}
	return out.Data
}

func namedUser(t *testing.T, pool *pgxpool.Pool, role, name string) uuid.UUID {
	t.Helper()
	id := testdb.User(t, pool, role)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = $2 WHERE id = $1`, id, name); err != nil {
		t.Fatalf("name user: %v", err)
	}
	return id
}

func TestUserDirectoryFiltersAndCounts(t *testing.T) {
	app, pool := newApp(t)
	ada := namedUser(t, pool, "editor", "Ada Directory")
	namedUser(t, pool, "author", "Grace Directory")
	gone := namedUser(t, pool, "author", "Linus Directory")
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+gone.String()+"/deactivate", adminToken, ""); status != http.StatusOK {
		t.Fatalf("deactivate = %d %s", status, body)
	}

	cases := []struct {
		query string
		want  int
	}{
		{"?q=directory", 3},
		{"?q=DIRECTORY&role=author", 2},
		{"?q=directory&status=active", 2},
		{"?q=directory&status=deactivated", 1},
		{"?q=100%25", 0},
	}
	for _, tc := range cases {
		if page := getUsers(t, app, adminToken, tc.query); page.Total != tc.want || len(page.Data) != tc.want {
			t.Errorf("%s: total %d with %d rows, want %d", tc.query, page.Total, len(page.Data), tc.want)
		}
	}

	page := getUsers(t, app, adminToken, "?q=directory&limit=1")
	if page.Total != 3 || len(page.Data) != 1 {
		t.Fatalf("limit=1: total %d with %d rows, want 3 with 1", page.Total, len(page.Data))
	}
	page = getUsers(t, app, adminToken, "?q=ada+directory")
	if len(page.Data) != 1 {
		t.Fatalf("q=ada directory: %d rows, want 1", len(page.Data))
	}
	first := page.Data[0]
	if first["id"] != ada.String() || first["can_publish"] != true || first["deactivated_at"] != nil {
		t.Fatalf("first row = %v, want Ada, publishing and active", first)
	}
	if _, ok := first["last_active_at"]; !ok {
		t.Fatalf("row has no last_active_at: %v", first)
	}

	// A link to the people with a role can outlive the role.
	if page := getUsers(t, app, adminToken, "?role=owner"); page.Total != 0 || len(page.Data) != 0 {
		t.Errorf("an unknown role: total %d with %d rows, want none", page.Total, len(page.Data))
	}
	for _, bad := range []string{"?role=Not+a+key", "?status=gone"} {
		if status, body := request(t, app, http.MethodGet, "/api/v1/admin/users"+bad, adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Errorf("GET /users%s = %d %s, want 422", bad, status, body)
		}
	}
}

func TestUserDirectoryWithUsersManageOnlyToken(t *testing.T) {
	app, pool := newApp(t)
	scoped, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "users only", Access: auth.AccessRead, Scopes: []string{string(auth.CapUsersManage)}})
	if err != nil {
		t.Fatal(err)
	}
	namedUser(t, pool, "editor", "Scoped Directory")
	page := getUsers(t, app, scoped, "?q=scoped")
	if page.Total != 1 || len(page.Data) != 1 {
		t.Fatalf("users = %v (total %d), want one row", page.Data, page.Total)
	}
	if _, ok := page.Data[0]["email"]; !ok {
		t.Fatalf("users:manage token got %v, want the directory row with email", page.Data[0])
	}
}

func TestUserDirectoryLastActiveSurvivesSignOut(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "active@example.test")
	if resp := login(t, app, "active@example.test", sessionPassword); resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM admin_sessions`); err != nil {
		t.Fatal(err)
	}
	page := getUsers(t, app, adminToken, "?q=active@example.test")
	if len(page.Data) != 1 || page.Data[0]["last_active_at"] == nil {
		t.Fatalf("users = %v, want one row with last_active_at", page.Data)
	}
}

func TestPeopleSearchHidesPrivateFields(t *testing.T) {
	app, pool := newApp(t)
	namedUser(t, pool, "editor", "Rita Reviewer")
	gone := namedUser(t, pool, "editor", "Rita Gone")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	contributor, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "contributor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	page := getUsers(t, app, contributor, "?q=rita&status=deactivated")
	if page.Total != 1 || len(page.Data) != 1 {
		t.Fatalf("people = %v (total %d), want only the active Rita", page.Data, page.Total)
	}
	person := page.Data[0]
	if person["name"] != "Rita Reviewer" || person["role"] != "editor" {
		t.Fatalf("person = %v", person)
	}
	for _, field := range []string{"email", "can_publish", "deactivated_at", "last_active_at"} {
		if _, ok := person[field]; ok {
			t.Errorf("non-admin sees %s: %v", field, person)
		}
	}
	if page := getUsers(t, app, contributor, "?q=example"); page.Total != 0 {
		t.Fatalf("q matched %d people by email, want 0", page.Total)
	}
}

func TestPatchUserCanPublish(t *testing.T) {
	app, pool := newApp(t)
	authorID := testdb.User(t, pool, "author")
	authorToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), authorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/users/" + authorID.String()

	status, body := request(t, app, http.MethodPatch, path, adminToken, `{"can_publish":false}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"can_publish":false`) {
		t.Fatalf("withdraw publishing = %d %s", status, body)
	}
	e := createPage(t, app, authorToken, "no-publish")
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", authorToken,
		`{"status":"published"}`); status != http.StatusForbidden {
		t.Fatalf("publish without permission = %d %s, want 403", status, raw)
	}

	status, body = request(t, app, http.MethodPatch, path, adminToken, `{"role":"editor","can_publish":true}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"role":"editor"`) || !strings.Contains(string(body), `"can_publish":true`) {
		t.Fatalf("role and publishing in one save = %d %s", status, body)
	}

	contributor := testdb.User(t, pool, "contributor")
	admin := testdb.User(t, pool, "administrator")
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/admin/users/" + contributor.String(), `{"can_publish":true}`},
		{"/api/v1/admin/users/" + admin.String(), `{"can_publish":false}`},
		{path, `{}`},
		{path, `{"role":"owner"}`},
	} {
		if status, body := request(t, app, http.MethodPatch, tc.path, adminToken, tc.body); status != http.StatusUnprocessableEntity {
			t.Errorf("PATCH %s = %d %s, want 422", tc.body, status, body)
		}
	}
	if status, body := request(t, app, http.MethodPatch, "/api/v1/admin/users/"+uuid.NewString(), adminToken, `{"can_publish":false}`); status != http.StatusNotFound {
		t.Fatalf("PATCH unknown user = %d %s, want 404", status, body)
	}
}

func TestDeactivateRevokesAccessAndKeepsContent(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "leaver@example.test")
	var userID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'leaver@example.test'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "leaver@example.test", sessionPassword))
	apiToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), userID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	scopedToken, _, err := auth.NewStore(pool).IssueToken(t.Context(), userID, auth.Credential{},
		auth.NewToken{Name: "scoped", Access: auth.AccessRead, Scopes: []string{string(auth.CapEntriesRead)}})
	if err != nil {
		t.Fatal(err)
	}
	oauthToken := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapEntriesRead)})
	entry := createPage(t, app, apiToken, "kept")
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/entries", scopedToken, ""); status != http.StatusOK {
		t.Fatalf("scoped token before deactivation = %d %s, want 200", status, body)
	}

	path := "/api/v1/admin/users/" + userID.String()
	status, body := request(t, app, http.MethodPost, path+"/deactivate", adminToken, "")
	if status != http.StatusOK || strings.Contains(string(body), `"deactivated_at":null`) {
		t.Fatalf("deactivate = %d %s", status, body)
	}

	var left int
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM admin_sessions WHERE user_id = $1) +
		(SELECT count(*) FROM api_tokens WHERE user_id = $1) +
		(SELECT count(*) FROM oauth_access_tokens WHERE user_id = $1)`, userID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("sessions and tokens after deactivation = %d, want 0", left)
	}
	for name, token := range map[string]string{"api token": apiToken, "scoped api token": scopedToken, "oauth token": oauthToken} {
		if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", token, ""); status != http.StatusUnauthorized {
			t.Errorf("%s after deactivation = %d, want 401", name, status)
		}
	}
	if resp := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", cookie.Name+"="+cookie.Value, false, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("old session after deactivation = %d, want 401", resp.StatusCode)
	}
	if resp := login(t, app, "leaver@example.test", sessionPassword); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login while deactivated = %d, want 401", resp.StatusCode)
	}
	var author *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT author_id FROM entries WHERE id = $1`, entry.ID).Scan(&author); err != nil {
		t.Fatalf("entry after deactivation: %v", err)
	}
	if author == nil || *author != userID {
		t.Fatalf("entry author = %v, want %s", author, userID)
	}

	status, body = request(t, app, http.MethodPost, path+"/reactivate", adminToken, "")
	if status != http.StatusOK || !strings.Contains(string(body), `"deactivated_at":null`) {
		t.Fatalf("reactivate = %d %s", status, body)
	}
	if resp := login(t, app, "leaver@example.test", sessionPassword); resp.StatusCode != http.StatusOK {
		t.Fatalf("login after reactivation = %d, want 200", resp.StatusCode)
	}
}

func TestLastActiveAdministratorStays(t *testing.T) {
	app, pool := newApp(t)
	var adminID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE role = 'administrator'`).Scan(&adminID); err != nil {
		t.Fatalf("find admin: %v", err)
	}
	path := "/api/v1/admin/users/" + adminID
	if status, body := request(t, app, http.MethodPost, path+"/deactivate", adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("deactivate last admin = %d %s, want 422", status, body)
	}

	second := testdb.User(t, pool, "administrator")
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+second.String()+"/deactivate", adminToken, ""); status != http.StatusOK {
		t.Fatalf("deactivate second admin = %d %s, want 200", status, body)
	}
	// A deactivated administrator does not count toward keeping one.
	if status, body := request(t, app, http.MethodPatch, path, adminToken, `{"role":"editor"}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("demote last active admin = %d %s, want 422", status, body)
	}
	if status, body := request(t, app, http.MethodPut, path+"/role", adminToken, `{"role":"editor"}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("PUT role on last active admin = %d %s, want 422", status, body)
	}
	if status, body := request(t, app, http.MethodDelete, path, adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("delete last active admin = %d %s, want 422", status, body)
	}
}

func TestAdminPasswordReset(t *testing.T) {
	app, pool := newApp(t)
	userID := testdb.User(t, pool, "editor")
	path := "/api/v1/admin/users/" + userID.String() + "/password-reset"
	if status, body := request(t, app, http.MethodPost, path, adminToken, ""); status != http.StatusAccepted {
		t.Fatalf("password reset = %d %s, want 202", status, body)
	}
	var queued int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'password_reset_mail' AND args->>'user_id' = $1`,
		userID.String()).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued reset mails = %d (%v), want 1", queued, err)
	}
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+uuid.NewString()+"/password-reset", adminToken, ""); status != http.StatusNotFound {
		t.Fatalf("reset unknown user = %d %s, want 404", status, body)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = $2 WHERE id = $1`, userID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if status, body := request(t, app, http.MethodPost, path, adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("reset deactivated user = %d %s, want 422", status, body)
	}
}

func TestAdminPasswordResetWithoutMail(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Auth = auth.NewStore(d.Pool) })
	userID := testdb.User(t, pool, "editor")
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+userID.String()+"/password-reset", adminToken, "")
	if status != http.StatusServiceUnavailable || !strings.Contains(string(body), "email delivery is not configured") {
		t.Fatalf("reset without mail = %d %s, want 503", status, body)
	}
}

var resetLink = regexp.MustCompile(`https://admin\.example/reset-password#token=([0-9a-f]{64})`)

func TestPasswordResetMailLinkSetsPassword(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "forgot@example.test")
	var userID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'forgot@example.test'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+userID.String()+"/password-reset", adminToken, ""); status != http.StatusAccepted {
		t.Fatalf("password reset = %d %s, want 202", status, body)
	}
	mailer := &recordingMailer{}
	worker := auth.NewPasswordResetWorker(pool, mailer, "https://admin.example/")
	if err := worker.Work(t.Context(), &river.Job[auth.PasswordResetMailArgs]{Args: auth.PasswordResetMailArgs{UserID: userID}}); err != nil {
		t.Fatalf("work reset job: %v", err)
	}
	if len(mailer.sent) != 1 || mailer.sent[0].To != "forgot@example.test" {
		t.Fatalf("sent = %+v, want one mail to forgot@example.test", mailer.sent)
	}
	match := resetLink.FindStringSubmatch(mailer.sent[0].Text)
	if match == nil {
		t.Fatalf("no reset link in %q", mailer.sent[0].Text)
	}
	body := `{"token":"` + match[1] + `","password":"a brand new password"}`
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusNoContent {
		t.Fatalf("reset with mailed link = %d, want 204", r.StatusCode)
	}
	if resp := login(t, app, "forgot@example.test", "a brand new password"); resp.StatusCode != http.StatusOK {
		t.Fatalf("login with new password = %d, want 200", resp.StatusCode)
	}
}
