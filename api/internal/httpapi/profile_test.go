package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
)

// passwordUser creates a user with role and sessionPassword, signs them in and
// returns the id, email and session cookie value.
func passwordUser(t *testing.T, app *fiber.App, pool *pgxpool.Pool, role auth.Role) (uuid.UUID, string, string) {
	t.Helper()
	store := auth.NewStore(pool)
	email := uuid.NewString() + "@example.test"
	u, err := store.CreateUser(t.Context(), email, "Person", role)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	reset, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(t.Context(), reset, sessionPassword); err != nil {
		t.Fatalf("set password: %v", err)
	}
	return u.ID, email, sessionCookie(t, login(t, app, email, sessionPassword)).Value
}

// cookieCall sends a request as the browser session cookie with the CSRF header.
func cookieCall(t *testing.T, app *fiber.App, method, path, cookie, body string) (int, []byte) {
	t.Helper()
	resp := cookieRequest(t, app, method, path, cookie, true, body)
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func decodeProfile(t *testing.T, body []byte) auth.Profile {
	t.Helper()
	var out struct{ Data auth.Profile }
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode profile %s: %v", body, err)
	}
	return out.Data
}

func TestProfileUpdate(t *testing.T) {
	app, pool := newApp(t)
	_, email, token := passwordUser(t, app, pool, auth.RoleEditor)

	status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", token, "")
	p := decodeProfile(t, body)
	if status != http.StatusOK || p.Email != email || p.Theme != "system" || p.EmailManagedBy != nil || p.AvatarURL != nil {
		t.Fatalf("GET session = %d %s", status, body)
	}
	// The admin interface language belongs to the per-user preferences, not the profile.
	if strings.Contains(string(body), "admin_language") {
		t.Fatalf("GET session carries admin_language: %s", body)
	}

	status, body = cookieCall(t, app, http.MethodPatch, "/api/v1/admin/session", token,
		`{"name":" Dana Cohen ","display_name":"Dana","time_zone":"Asia/Jerusalem","theme":"dark"}`)
	p = decodeProfile(t, body)
	if status != http.StatusOK || p.Name != "Dana Cohen" || p.DisplayName != "Dana" ||
		p.TimeZone != "Asia/Jerusalem" || p.Theme != "dark" {
		t.Fatalf("PATCH session = %d %s", status, body)
	}

	status, body = cookieCall(t, app, http.MethodPatch, "/api/v1/admin/session", token, `{"theme":"light"}`)
	p = decodeProfile(t, body)
	if status != http.StatusOK || p.Theme != "light" || p.DisplayName != "Dana" || p.TimeZone != "Asia/Jerusalem" {
		t.Fatalf("partial PATCH changed other fields: %d %s", status, body)
	}

	for _, tc := range []struct{ body, field string }{
		{`{"name":"  "}`, "name"},
		{`{"display_name":"` + strings.Repeat("x", 201) + `"}`, "display_name"},
		{`{"time_zone":"Mars/Olympus"}`, "time_zone"},
		{`{"time_zone":"Local"}`, "time_zone"},
		{`{"theme":"neon"}`, "theme"},
	} {
		status, body := cookieCall(t, app, http.MethodPatch, "/api/v1/admin/session", token, tc.body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"`+tc.field+`"`) {
			t.Errorf("PATCH %s = %d %s, want 422 on %s", tc.body, status, body, tc.field)
		}
	}
	_, body = cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", token, "")
	if p := decodeProfile(t, body); p.Name != "Dana Cohen" || p.Theme != "light" {
		t.Fatalf("rejected PATCH changed the profile: %s", body)
	}
}

func TestProfileAvatar(t *testing.T) {
	app, pool := newApp(t)
	_, _, token := passwordUser(t, app, pool, auth.RoleAuthor)
	insertMedia := func(mime string) uuid.UUID {
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
			VALUES ($1, $2, 'f', $3, 1, 'x')`, id, "2026/12/"+id.String(), mime); err != nil {
			t.Fatalf("insert media: %v", err)
		}
		return id
	}
	png := insertMedia("image/png")
	pdf := insertMedia("application/pdf")

	status, body := cookieCall(t, app, http.MethodPut, "/api/v1/admin/session/avatar", token, `{"media_id":"`+pdf.String()+`"}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"media_id"`) {
		t.Fatalf("PDF avatar = %d %s, want 422", status, body)
	}
	status, body = cookieCall(t, app, http.MethodPut, "/api/v1/admin/session/avatar", token, `{"media_id":"`+uuid.NewString()+`"}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown media avatar = %d %s, want 422", status, body)
	}

	status, body = cookieCall(t, app, http.MethodPut, "/api/v1/admin/session/avatar", token, `{"media_id":"`+png.String()+`"}`)
	p := decodeProfile(t, body)
	if status != http.StatusOK || p.AvatarMediaID == nil || *p.AvatarMediaID != png || p.AvatarURL == nil ||
		*p.AvatarURL != "/media/2026/12/"+png.String() {
		t.Fatalf("PNG avatar = %d %s", status, body)
	}

	status, body = cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session/avatar", token, "")
	if p := decodeProfile(t, body); status != http.StatusOK || p.AvatarMediaID != nil || p.AvatarURL != nil {
		t.Fatalf("DELETE avatar = %d %s", status, body)
	}
	var stillThere bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM media WHERE id = $1)`, png).Scan(&stillThere); err != nil || !stillThere {
		t.Fatalf("removing the avatar deleted the media item: %v", err)
	}
}

type recordingMailer struct {
	mu   sync.Mutex
	sent []auth.Mail
}

func (m *recordingMailer) Send(_ context.Context, mail auth.Mail) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, mail)
	return nil
}

// runEmailJobs works every queued email change job through mailer and removes it.
func runEmailJobs(t *testing.T, pool *pgxpool.Pool, mailer auth.Mailer) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `DELETE FROM river_job WHERE kind = $1 RETURNING args`, auth.EmailChangeMailArgs{}.Kind())
	if err != nil {
		t.Fatalf("take email jobs: %v", err)
	}
	var queued []auth.EmailChangeMailArgs
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var args auth.EmailChangeMailArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			t.Fatal(err)
		}
		queued = append(queued, args)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	worker := auth.NewEmailChangeWorker(pool, mailer, "https://admin.example/")
	for _, args := range queued {
		if err := worker.Work(t.Context(), &river.Job[auth.EmailChangeMailArgs]{Args: args}); err != nil {
			t.Fatalf("work email job: %v", err)
		}
	}
}

var confirmToken = regexp.MustCompile(`https://admin\.example/confirm-email#token=([0-9a-f]{64})`)

func linkToken(t *testing.T, m auth.Mail) string {
	t.Helper()
	match := confirmToken.FindStringSubmatch(m.Text)
	if match == nil {
		t.Fatalf("no confirmation link in %q", m.Text)
	}
	return match[1]
}

func TestEmailChangeRequestAndConfirm(t *testing.T) {
	app, pool := newApp(t)
	userID, oldEmail, token := passwordUser(t, app, pool, auth.RoleEditor)
	_, otherEmail, _ := passwordUser(t, app, pool, auth.RoleAuthor)
	const path = "/api/v1/admin/session/email-change"

	if status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":"new@example.test","current_password":"wrong password"}`); status != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d %s, want 401", status, body)
	}
	if n := reauthFailures(t, pool, userID); n != 1 {
		t.Fatalf("wrong password recorded %d reauth_password failures, want 1", n)
	}
	if status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":"`+otherEmail+`","current_password":"`+sessionPassword+`"}`); status != http.StatusConflict {
		t.Fatalf("taken email = %d %s, want 409", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodGet, path, token, ""); status != http.StatusNotFound {
		t.Fatalf("rejected requests left a pending change: %d %s", status, body)
	}

	status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":" New@Example.test ","current_password":"`+sessionPassword+`"}`)
	if status != http.StatusAccepted || !strings.Contains(string(body), `"new_email":"new@example.test"`) {
		t.Fatalf("request = %d %s", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodGet, path, token, ""); status != http.StatusOK || !strings.Contains(string(body), "new@example.test") {
		t.Fatalf("show = %d %s", status, body)
	}

	mailer := &recordingMailer{}
	runEmailJobs(t, pool, mailer)
	if len(mailer.sent) != 2 {
		t.Fatalf("sent %d mails, want confirmation and notice: %+v", len(mailer.sent), mailer.sent)
	}
	var link string
	var noticed bool
	for _, m := range mailer.sent {
		switch m.To {
		case "new@example.test":
			link = linkToken(t, m)
		case oldEmail:
			noticed = strings.Contains(m.Text, "new@example.test") && !confirmToken.MatchString(m.Text)
		}
	}
	if link == "" || !noticed {
		t.Fatalf("mail = %+v, want a link to the new address and a link-free notice to %s", mailer.sent, oldEmail)
	}

	confirm := func(token string) (int, []byte) {
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/email-change/confirm", "", true, `{"token":"`+token+`"}`)
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body
	}
	if status, body := confirm(strings.Repeat("0", 64)); status != http.StatusBadRequest {
		t.Fatalf("unknown token = %d %s, want 400", status, body)
	}
	if status, body := confirm(link); status != http.StatusOK || !strings.Contains(string(body), `"email":"new@example.test"`) {
		t.Fatalf("confirm = %d %s", status, body)
	}
	var email string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil || email != "new@example.test" {
		t.Fatalf("email after confirm = %q, %v", email, err)
	}
	if status, _ := confirm(link); status != http.StatusBadRequest {
		t.Fatalf("second use of the link = %d, want 400", status)
	}
	if status, _ := cookieCall(t, app, http.MethodGet, path, token, ""); status != http.StatusNotFound {
		t.Fatalf("pending change survived its confirmation: %d", status)
	}
}

func TestEmailChangeExpiredTakenResendAndCancel(t *testing.T) {
	app, pool := newApp(t)
	userID, _, token := passwordUser(t, app, pool, auth.RoleEditor)
	const path = "/api/v1/admin/session/email-change"
	confirm := func(token string) int {
		return cookieRequest(t, app, http.MethodPost, "/api/v1/admin/email-change/confirm", "", true, `{"token":"`+token+`"}`).StatusCode
	}
	requestChange := func(to string) string {
		t.Helper()
		if status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":"`+to+`","current_password":"`+sessionPassword+`"}`); status != http.StatusAccepted {
			t.Fatalf("request = %d %s", status, body)
		}
		mailer := &recordingMailer{}
		runEmailJobs(t, pool, mailer)
		for _, m := range mailer.sent {
			if m.To == to {
				return linkToken(t, m)
			}
		}
		t.Fatalf("no confirmation mail to %s", to)
		return ""
	}

	expired := requestChange("later@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE email_changes SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if status := confirm(expired); status != http.StatusGone {
		t.Fatalf("expired link = %d, want 410", status)
	}

	first := requestChange("taken@example.test")
	status, body := cookieCall(t, app, http.MethodPost, path+"/resend", token, "")
	if status != http.StatusAccepted {
		t.Fatalf("resend = %d %s", status, body)
	}
	mailer := &recordingMailer{}
	runEmailJobs(t, pool, mailer)
	if len(mailer.sent) != 1 || mailer.sent[0].To != "taken@example.test" {
		t.Fatalf("resend sent %+v, want one confirmation to the new address", mailer.sent)
	}
	second := linkToken(t, mailer.sent[0])
	if status := confirm(first); status != http.StatusBadRequest {
		t.Fatalf("link replaced by resend = %d, want 400", status)
	}

	if _, err := auth.NewStore(pool).CreateUser(t.Context(), "taken@example.test", "Someone", auth.RoleAuthor); err != nil {
		t.Fatal(err)
	}
	if status := confirm(second); status != http.StatusConflict {
		t.Fatalf("confirm to an address taken meanwhile = %d, want 409", status)
	}

	if status, body := cookieCall(t, app, http.MethodDelete, path, token, ""); status != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", status, body)
	}
	if status := confirm(second); status != http.StatusBadRequest {
		t.Fatalf("link after cancel = %d, want 400", status)
	}
	if status, _ := cookieCall(t, app, http.MethodDelete, path, token, ""); status != http.StatusNotFound {
		t.Fatalf("second cancel = %d, want 404", status)
	}
	if status, _ := cookieCall(t, app, http.MethodPost, path+"/resend", token, ""); status != http.StatusNotFound {
		t.Fatalf("resend without a pending change = %d, want 404", status)
	}
}

// requestEmailChange starts a change to the address to and returns the token
// of the link mailed there.
func requestEmailChange(t *testing.T, app *fiber.App, pool *pgxpool.Pool, cookie, to string) string {
	t.Helper()
	if status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change", cookie,
		`{"new_email":"`+to+`","current_password":"`+sessionPassword+`"}`); status != http.StatusAccepted {
		t.Fatalf("request email change = %d %s, want 202", status, body)
	}
	mailer := &recordingMailer{}
	runEmailJobs(t, pool, mailer)
	for _, m := range mailer.sent {
		if m.To == to {
			return linkToken(t, m)
		}
	}
	t.Fatalf("no confirmation mail to %s", to)
	return ""
}

// Someone who knew the password can have asked for the change, so recovering
// the account must stop its link.
func TestPendingEmailChangeEndsWithThePasswordOrTheAccount(t *testing.T) {
	const newPassword = "a brand new passphrase 9471"
	tests := []struct {
		name string
		end  func(t *testing.T, app *fiber.App, pool *pgxpool.Pool, userID uuid.UUID, email, cookie string)
	}{
		{"password reset", func(t *testing.T, _ *fiber.App, pool *pgxpool.Pool, _ uuid.UUID, email, _ string) {
			store := auth.NewStore(pool)
			reset, _, err := store.CreateResetToken(t.Context(), email)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.ResetPassword(t.Context(), reset, newPassword); err != nil {
				t.Fatal(err)
			}
		}},
		{"password change", func(t *testing.T, app *fiber.App, _ *pgxpool.Pool, _ uuid.UUID, _, cookie string) {
			if status, body := cookieCall(t, app, http.MethodPut, "/api/v1/admin/session/password", cookie,
				`{"current_password":"`+sessionPassword+`","new_password":"`+newPassword+`"}`); status != http.StatusNoContent {
				t.Fatalf("change password = %d %s", status, body)
			}
			// The person stays signed in, sees no pending change and can start it again.
			if status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session/email-change", cookie, ""); status != http.StatusNotFound {
				t.Fatalf("pending change after a password change = %d %s, want 404", status, body)
			}
			if status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change", cookie,
				`{"new_email":"again@example.test","current_password":"`+newPassword+`"}`); status != http.StatusAccepted {
				t.Fatalf("new request after a password change = %d %s, want 202", status, body)
			}
		}},
		{"deactivation", func(t *testing.T, app *fiber.App, _ *pgxpool.Pool, userID uuid.UUID, _, _ string) {
			if status, body := request(t, app, http.MethodPost, "/api/v1/admin/users/"+userID.String()+"/deactivate", adminToken, ""); status != http.StatusOK {
				t.Fatalf("deactivate = %d %s", status, body)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, pool := newApp(t)
			userID, email, cookie := passwordUser(t, app, pool, auth.RoleEditor)
			link := requestEmailChange(t, app, pool, cookie, "attacker@example.test")
			tt.end(t, app, pool, userID, email, cookie)

			resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/email-change/confirm", "", true, `{"token":"`+link+`"}`)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("confirm after the %s = %d, want 400", tt.name, resp.StatusCode)
			}
			var got string
			if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, userID).Scan(&got); err != nil || got != email {
				t.Errorf("email = %q, %v, want %q kept", got, err, email)
			}
		})
	}
}

func TestEmailChangeWithoutMailerIsUnavailable(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Auth = auth.NewStore(d.Pool) })
	userID, _, token := passwordUser(t, app, pool, auth.RoleEditor)
	const path = "/api/v1/admin/session/email-change"
	status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":"new@example.test","current_password":"`+sessionPassword+`"}`)
	if status != http.StatusServiceUnavailable || !strings.Contains(string(body), "email delivery is not configured") {
		t.Fatalf("request without a mailer = %d %s, want 503", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodPost, path+"/resend", token, ""); status != http.StatusServiceUnavailable {
		t.Fatalf("resend without a mailer = %d %s, want 503", status, body)
	}
	var changes, jobs int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM email_changes WHERE user_id = $1),
		(SELECT count(*) FROM river_job WHERE kind = $2)`, userID, auth.EmailChangeMailArgs{}.Kind()).Scan(&changes, &jobs); err != nil {
		t.Fatal(err)
	}
	if changes != 0 || jobs != 0 {
		t.Fatalf("unavailable request stored %d changes and queued %d jobs", changes, jobs)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE users SET email_managed_by = 'Google' WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if status, body := cookieCall(t, app, http.MethodPost, path, token, `{"new_email":"new@example.test","current_password":"`+sessionPassword+`"}`); status != http.StatusForbidden {
		t.Fatalf("managed email without a mailer = %d %s, want 403", status, body)
	}
}

func TestEmailManagedByIdentityProviderIsReadOnly(t *testing.T) {
	app, pool := newApp(t)
	userID, _, token := passwordUser(t, app, pool, auth.RoleEditor)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET email_managed_by = 'Google' WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	_, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", token, "")
	if p := decodeProfile(t, body); p.EmailManagedBy == nil || *p.EmailManagedBy != "Google" {
		t.Fatalf("GET session = %s, want email_managed_by Google", body)
	}
	status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change", token,
		`{"new_email":"new@example.test","current_password":"`+sessionPassword+`"}`)
	if status != http.StatusForbidden {
		t.Fatalf("change of a managed email = %d %s, want 403", status, body)
	}
}

func TestEmailChangeRequestsAreRateLimited(t *testing.T) {
	app, pool := newApp(t)
	_, _, token := passwordUser(t, app, pool, auth.RoleEditor)
	body := `{"new_email":"new@example.test","current_password":"` + sessionPassword + `"}`
	for i := range 5 {
		if status, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change", token, body); status != http.StatusAccepted {
			t.Fatalf("request %d = %d %s", i+1, status, out)
		}
	}
	if status, _ := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change/resend", token, ""); status != http.StatusTooManyRequests {
		t.Fatalf("sixth mail in an hour = %d, want 429", status)
	}
}

func TestLeaveSite(t *testing.T) {
	app, pool := newApp(t)
	adminID, _, adminTok := passwordUser(t, app, pool, auth.RoleAdministrator)
	if _, err := pool.Exec(t.Context(), `DELETE FROM users WHERE id <> $1`, adminID); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/admin/session/account"
	if status, body := cookieCall(t, app, http.MethodDelete, path, adminTok, `{"current_password":"`+sessionPassword+`"}`); status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "administrator") {
		t.Fatalf("last administrator leaving = %d %s, want 422", status, body)
	}

	editorID, _, editorTok := passwordUser(t, app, pool, auth.RoleEditor)
	if status, body := cookieCall(t, app, http.MethodDelete, path, editorTok, `{"current_password":"wrong password"}`); status != http.StatusUnauthorized {
		t.Fatalf("leave with wrong password = %d %s, want 401", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodDelete, path, editorTok, `{"current_password":"`+sessionPassword+`"}`); status != http.StatusNoContent {
		t.Fatalf("leave = %d %s, want 204", status, body)
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, editorID).Scan(&exists); err != nil || exists {
		t.Fatalf("user still exists after leaving: %v", err)
	}
}

func reauthFailures(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history
		WHERE user_id = $1 AND method = 'reauth_password' AND NOT success`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLeaveSitePasswordGuessesAreLimited(t *testing.T) {
	app, pool := newApp(t)
	userID, _, token := passwordUser(t, app, pool, auth.RoleEditor)
	const path = "/api/v1/admin/session/account"
	for i := range 10 {
		if status, body := cookieCall(t, app, http.MethodDelete, path, token, `{"current_password":"guess`+fmt.Sprint(i)+`"}`); status != http.StatusUnauthorized {
			t.Fatalf("guess %d = %d %s, want 401", i+1, status, body)
		}
	}
	if n := reauthFailures(t, pool, userID); n != 10 {
		t.Fatalf("recorded %d reauth_password failures, want 10", n)
	}
	if status, body := cookieCall(t, app, http.MethodDelete, path, token, `{"current_password":"`+sessionPassword+`"}`); status != http.StatusTooManyRequests {
		t.Fatalf("correct password after 10 guesses = %d %s, want 429", status, body)
	}
	// A fresh app has a fresh in-memory limiter; the recorded failures still stop it.
	fresh := httpapi.New(httpapi.Deps{Pool: pool, Auth: auth.NewStore(pool)})
	if status, body := cookieCall(t, fresh, http.MethodDelete, path, token, `{"current_password":"`+sessionPassword+`"}`); status != http.StatusTooManyRequests {
		t.Fatalf("correct password on another replica = %d %s, want 429", status, body)
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, userID).Scan(&exists); err != nil || !exists {
		t.Fatalf("account deleted despite the limit: %v", err)
	}
}

func TestOAuthTokenCannotChangeTheAccount(t *testing.T) {
	app, pool := newApp(t)
	userID, email, _ := passwordUser(t, app, pool, auth.RoleEditor)
	mediaID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
		VALUES ($1, $2, 'f', 'image/png', 1, 'x')`, mediaID, "2026/12/"+mediaID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO email_changes (user_id, new_email, expires_at)
		VALUES ($1, 'pending@example.test', now() + interval '1 hour')`, userID); err != nil {
		t.Fatal(err)
	}
	token := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapEntriesRead)})
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/v1/admin/session", `{"name":"Agent"}`},
		{http.MethodGet, "/api/v1/admin/session/email-change", ""},
		{http.MethodPut, "/api/v1/admin/session/avatar", `{"media_id":"` + mediaID.String() + `"}`},
		{http.MethodDelete, "/api/v1/admin/session/avatar", ""},
		{http.MethodPost, "/api/v1/admin/session/email-change", `{"new_email":"agent@example.test","current_password":"` + sessionPassword + `"}`},
		{http.MethodPost, "/api/v1/admin/session/email-change/resend", ""},
		{http.MethodDelete, "/api/v1/admin/session/email-change", ""},
		{http.MethodDelete, "/api/v1/admin/session/account", `{"current_password":"` + sessionPassword + `"}`},
	} {
		if status, body := request(t, app, r.method, r.path, token, r.body); status != http.StatusForbidden {
			t.Errorf("%s %s with an OAuth token = %d %s, want 403", r.method, r.path, status, body)
		}
	}
	var name, pendingEmail string
	var avatar *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT u.name, u.avatar_media_id, c.new_email
		FROM users u JOIN email_changes c ON c.user_id = u.id WHERE u.id = $1`, userID).Scan(&name, &avatar, &pendingEmail); err != nil {
		t.Fatalf("account or pending change gone after OAuth calls: %v", err)
	}
	if name != "Person" || avatar != nil || pendingEmail != "pending@example.test" {
		t.Fatalf("OAuth calls changed the account: name %q, avatar %v, pending %q", name, avatar, pendingEmail)
	}

	cookie := sessionCookie(t, login(t, app, email, sessionPassword)).Value
	resp := cookieRequest(t, app, http.MethodPatch, "/api/v1/admin/session", cookie, true, `{"name":"Person Again"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH with the session cookie = %d, want 200", resp.StatusCode)
	}
	resp = cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/avatar", cookie, true, `{"media_id":"`+mediaID.String()+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT avatar with the session cookie = %d, want 200", resp.StatusCode)
	}
}

func TestAccountSecurityRoutesNeedASessionCookie(t *testing.T) {
	app, pool := newApp(t)
	userID, _, cookie := passwordUser(t, app, pool, auth.RoleEditor)
	personal, _, err := auth.NewStore(pool).CreateToken(t.Context(), userID, "automation", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO email_changes (user_id, new_email, expires_at)
		VALUES ($1, 'pending@example.test', now() + interval '1 hour')`, userID); err != nil {
		t.Fatal(err)
	}
	routes := []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/admin/session/email-change", `{"new_email":"token@example.test","current_password":"` + sessionPassword + `"}`},
		{http.MethodPost, "/api/v1/admin/session/email-change/resend", ""},
		{http.MethodDelete, "/api/v1/admin/session/email-change", ""},
		{http.MethodDelete, "/api/v1/admin/session/account", `{"current_password":"` + sessionPassword + `"}`},
	}
	for _, r := range routes {
		if status, body := request(t, app, r.method, r.path, personal, r.body); status != http.StatusForbidden || !strings.Contains(string(body), "browser session cookie") {
			t.Errorf("%s %s with a personal token = %d %s, want 403", r.method, r.path, status, body)
		}
	}
	var pending string
	if err := pool.QueryRow(t.Context(), `SELECT c.new_email FROM email_changes c JOIN users u ON u.id = c.user_id
		WHERE c.user_id = $1`, userID).Scan(&pending); err != nil || pending != "pending@example.test" {
		t.Fatalf("personal token changed the pending change or account: %q, %v", pending, err)
	}

	if status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change/resend", cookie, ""); status != http.StatusAccepted {
		t.Fatalf("resend with the session cookie = %d %s, want 202", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session/email-change", cookie, ""); status != http.StatusNoContent {
		t.Fatalf("cancel with the session cookie = %d %s, want 204", status, body)
	}
	if status, body := cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session/account", cookie, `{"current_password":"`+sessionPassword+`"}`); status != http.StatusNoContent {
		t.Fatalf("leave with the session cookie = %d %s, want 204", status, body)
	}
}

func TestSessionReportsEffectiveCanPublish(t *testing.T) {
	app, pool := newApp(t)
	cases := []struct {
		role      auth.Role
		withdrawn bool
		want      bool
	}{
		{auth.RoleEditor, false, true},
		{auth.RoleEditor, true, false},
		{auth.RoleAuthor, false, true},
		{auth.RoleAuthor, true, false},
		{auth.RoleContributor, false, false},
		{auth.RoleAdministrator, false, true},
		{auth.RoleAdministrator, true, true},
	}
	for _, tc := range cases {
		id, _, token := passwordUser(t, app, pool, tc.role)
		if tc.withdrawn {
			if _, err := pool.Exec(t.Context(), `UPDATE users SET can_publish = false WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
		}
		status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", token, "")
		var out struct {
			Data struct {
				CanPublish *bool `json:"can_publish"`
			}
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
			t.Fatalf("%s session = %d %s", tc.role, status, body)
		}
		if out.Data.CanPublish == nil || *out.Data.CanPublish != tc.want {
			t.Errorf("%s withdrawn=%v: can_publish = %v, want %v", tc.role, tc.withdrawn, out.Data.CanPublish, tc.want)
		}
	}
}

func TestSessionCanPublishFollowsTokenScopes(t *testing.T) {
	app, pool := newApp(t)
	editor, _, _ := passwordUser(t, app, pool, auth.RoleEditor)
	cases := []struct {
		name   string
		scopes []auth.Capability
		want   bool
	}{
		{"read only", []auth.Capability{auth.CapEntriesRead}, false},
		{"publish_any", []auth.Capability{auth.CapEntriesPublishAny}, true},
	}
	for _, tc := range cases {
		token := scopedToken(t, pool, editor, tc.scopes...)
		status, body := opsJSON(t, app, http.MethodGet, "/api/v1/admin/session", token, nil)
		var out struct {
			Data struct {
				CanPublish *bool `json:"can_publish"`
			}
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
			t.Fatalf("%s session = %d %s", tc.name, status, body)
		}
		if out.Data.CanPublish == nil || *out.Data.CanPublish != tc.want {
			t.Errorf("%s token: can_publish = %v, want %v", tc.name, out.Data.CanPublish, tc.want)
		}
	}
}

func TestSessionListsEffectiveCapabilities(t *testing.T) {
	app, pool := newApp(t)
	editor, _, _ := passwordUser(t, app, pool, auth.RoleEditor)
	contributor, _, _ := passwordUser(t, app, pool, auth.RoleContributor)
	cases := []struct {
		name  string
		token string
		want  []string
		lacks []string
	}{
		{"scoped to entries:read", scopedToken(t, pool, editor, auth.CapEntriesRead), []string{"entries:read"}, nil},
		{"contributor", issue(t, auth.NewStore(pool), contributor, auth.NewToken{Name: "full"}), []string{
			string(auth.CapEntriesRead), string(auth.CapEntriesCreate), string(auth.CapEntriesEditOwn),
			string(auth.CapEntriesDeleteOwn), string(auth.CapTokensManageOwn), string(auth.CapPreferencesManageOwn),
		}, []string{"entries:publish_own", "entries:edit_any", "media:upload"}},
		{"editor", scopedToken(t, pool, editor, auth.CapEntriesEditAny, auth.CapMenusManage), []string{"entries:edit_any", "menus:manage"}, []string{"users:manage"}},
	}
	for _, tc := range cases {
		status, body := opsJSON(t, app, http.MethodGet, "/api/v1/admin/session", tc.token, nil)
		var out struct {
			Data struct {
				Capabilities []string `json:"capabilities"`
			}
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
			t.Fatalf("%s session = %d %s", tc.name, status, body)
		}
		got := map[string]bool{}
		for _, c := range out.Data.Capabilities {
			got[c] = true
		}
		if tc.want != nil && len(got) != len(tc.want) {
			t.Errorf("%s: capabilities = %v, want exactly %v", tc.name, out.Data.Capabilities, tc.want)
		}
		for _, c := range tc.want {
			if !got[c] {
				t.Errorf("%s: capabilities = %v, missing %s", tc.name, out.Data.Capabilities, c)
			}
		}
		for _, c := range tc.lacks {
			if got[c] {
				t.Errorf("%s: capabilities = %v, must not list %s", tc.name, out.Data.Capabilities, c)
			}
		}
	}
}

func TestSessionEditsOwnPublishedFollowsCanEditEntry(t *testing.T) {
	app, pool := newApp(t)
	author, _, authorCookie := passwordUser(t, app, pool, auth.RoleAuthor)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET can_publish = false WHERE id = $1`, author); err != nil {
		t.Fatal(err)
	}
	_, _, contributorCookie := passwordUser(t, app, pool, auth.RoleContributor)
	_, _, adminCookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	editor, _, _ := passwordUser(t, app, pool, auth.RoleEditor)
	cases := []struct {
		name   string
		cookie string
		token  string
		want   bool
	}{
		{"author with publishing withdrawn", authorCookie, "", true},
		{"contributor", contributorCookie, "", false},
		{"administrator", adminCookie, "", true},
		{"editor token scoped to entries:read", "", scopedToken(t, pool, editor, auth.CapEntriesRead), false},
	}
	for _, tc := range cases {
		var status int
		var body []byte
		if tc.cookie != "" {
			status, body = cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", tc.cookie, "")
		} else {
			status, body = opsJSON(t, app, http.MethodGet, "/api/v1/admin/session", tc.token, nil)
		}
		var out struct {
			Data struct {
				EditsOwnPublished *bool `json:"edits_own_published"`
			}
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
			t.Fatalf("%s session = %d %s", tc.name, status, body)
		}
		if out.Data.EditsOwnPublished == nil || *out.Data.EditsOwnPublished != tc.want {
			t.Errorf("%s: edits_own_published = %v, want %v", tc.name, out.Data.EditsOwnPublished, tc.want)
		}
	}
}

// The admin warns before a session ends from this time; a token has no
// browser session and gets none.
func TestSessionReportsWhenTheCookieSessionEnds(t *testing.T) {
	app, pool := newApp(t)
	editor, _, cookie := passwordUser(t, app, pool, auth.RoleEditor)
	if _, err := pool.Exec(t.Context(), `UPDATE session_policy SET idle_seconds = 360`); err != nil {
		t.Fatal(err)
	}
	read := func(status int, body []byte) *time.Time {
		t.Helper()
		var out struct {
			Data struct {
				SessionExpiresAt *time.Time `json:"session_expires_at"`
			}
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
			t.Fatalf("session = %d %s", status, body)
		}
		return out.Data.SessionExpiresAt
	}
	ends := read(cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", cookie, ""))
	if ends == nil {
		t.Fatal("session_expires_at missing for a cookie session")
	}
	if left := time.Until(*ends); left < 5*time.Minute || left > 6*time.Minute+5*time.Second {
		t.Fatalf("session ends in %v, want about 6m", left)
	}
	token := scopedToken(t, pool, editor, auth.CapEntriesRead)
	if ends := read(opsJSON(t, app, http.MethodGet, "/api/v1/admin/session", token, nil)); ends != nil {
		t.Fatalf("token session_expires_at = %v, want none", ends)
	}

	// Asking when the session ends must not keep it alive.
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET last_seen_at = now() - interval '2 minutes' WHERE user_id = $1`, editor); err != nil {
		t.Fatal(err)
	}
	status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session/expiry", cookie, "")
	var out struct {
		Data struct {
			ExpiresAt time.Time `json:"expires_at"`
		}
	}
	if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
		t.Fatalf("expiry = %d %s", status, body)
	}
	if left := time.Until(out.Data.ExpiresAt); left < 3*time.Minute+50*time.Second || left > 4*time.Minute+5*time.Second {
		t.Fatalf("expiry in %v, want about 4m", left)
	}
	var idle bool
	if err := pool.QueryRow(t.Context(), `SELECT last_seen_at < now() - interval '1 minute' FROM admin_sessions WHERE user_id = $1`, editor).Scan(&idle); err != nil || !idle {
		t.Fatalf("expiry moved last_seen_at (still idle = %v, err %v)", idle, err)
	}
	if status, _ := opsJSON(t, app, http.MethodGet, "/api/v1/admin/session/expiry", token, nil); status != http.StatusNotFound {
		t.Fatalf("token expiry = %d, want 404", status)
	}
}
