package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

var inviteLink = regexp.MustCompile(`https://admin\.example/accept-invite#token=([0-9a-f]{64})`)

type inviteBody struct {
	Data struct {
		ID          uuid.UUID `json:"id"`
		Status      string    `json:"status"`
		EmailStatus string    `json:"email_status"`
		ExpiresAt   time.Time `json:"expires_at"`
		Link        string    `json:"link"`
		State       string    `json:"state"`
		Email       string    `json:"email"`
		Role        string    `json:"role"`
		InvitedBy   string    `json:"invited_by_name"`
	} `json:"data"`
	State  string `json:"state"`
	Errors []struct {
		Field string `json:"field"`
	} `json:"errors"`
}

func decodeInvite(t *testing.T, body []byte) inviteBody {
	t.Helper()
	var out inviteBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

func inviteApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	return newApp(t, func(d *httpapi.Deps) {
		d.Auth.AdminURL = "https://admin.example/"
		d.Auth.SetPasswordBreachChecker(breachList{"password123"})
	})
}

// breachList reports every listed password as breached once.
type breachList []string

func (b breachList) Breaches(_ context.Context, password string) (int, error) {
	for _, p := range b {
		if p == password {
			return 1, nil
		}
	}
	return 0, nil
}

// takeInviteJobs removes every queued invite job and returns its args.
func takeInviteJobs(t *testing.T, pool *pgxpool.Pool) []auth.InviteMailArgs {
	t.Helper()
	rows, err := pool.Query(t.Context(), `DELETE FROM river_job WHERE kind = $1 RETURNING args`, auth.InviteMailArgs{}.Kind())
	if err != nil {
		t.Fatalf("take invite jobs: %v", err)
	}
	var queued []auth.InviteMailArgs
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var args auth.InviteMailArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			t.Fatal(err)
		}
		queued = append(queued, args)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return queued
}

// runInviteJobs works every queued invite job through mailer and removes it.
func runInviteJobs(t *testing.T, pool *pgxpool.Pool, mailer auth.Mailer) {
	t.Helper()
	worker := auth.NewInviteWorker(pool, mailer, "https://admin.example/")
	for _, args := range takeInviteJobs(t, pool) {
		job := &river.Job[auth.InviteMailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: args.InsertOpts().MaxAttempts}, Args: args}
		if err := worker.Work(t.Context(), job); err != nil {
			t.Fatalf("work invite job: %v", err)
		}
	}
}

func lastToken(t *testing.T, m *recordingMailer) string {
	t.Helper()
	if len(m.sent) == 0 {
		t.Fatal("no invitation was sent")
	}
	match := inviteLink.FindStringSubmatch(m.sent[len(m.sent)-1].Text)
	if match == nil {
		t.Fatalf("no invite link in %q", m.sent[len(m.sent)-1].Text)
	}
	return match[1]
}

// openInviteRequest posts body to an open invite route with the CSRF header
// the admin app sends.
func openInviteRequest(t *testing.T, app *fiber.App, path, body string) (int, inviteBody) {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, path, "", true, body)
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, decodeInvite(t, out)
}

func lookup(t *testing.T, app *fiber.App, token string) (int, inviteBody) {
	t.Helper()
	return openInviteRequest(t, app, "/api/v1/admin/invite/lookup", `{"token":"`+token+`"}`)
}

func accept(t *testing.T, app *fiber.App, token, password string) (int, inviteBody) {
	t.Helper()
	return openInviteRequest(t, app, "/api/v1/admin/invite/accept",
		`{"token":"`+token+`","name":"New Person","language":"en","password":"`+password+`"}`)
}

func userCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestInviteEmailedLinkResendAndRevoke(t *testing.T) {
	app, pool := inviteApp(t)
	mailer := &recordingMailer{}

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"new@example.test","role":"editor","can_publish":true,"note":"Welcome"}`)
	created := decodeInvite(t, body)
	if status != http.StatusCreated || created.Data.Status != "pending" || created.Data.Link != "" {
		t.Fatalf("create = %d %s, want 201 pending without a link", status, body)
	}
	if d := time.Until(created.Data.ExpiresAt); d < 7*24*time.Hour-time.Minute || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("expires in %v, want 7 days", d)
	}
	runInviteJobs(t, pool, mailer)
	if len(mailer.sent) != 1 || mailer.sent[0].To != "new@example.test" {
		t.Fatalf("sent = %+v, want one mail to new@example.test", mailer.sent)
	}
	for _, want := range []string{"Test", "editor", "Welcome"} {
		if !strings.Contains(mailer.sent[0].Text, want) {
			t.Errorf("mail text %q lacks %q", mailer.sent[0].Text, want)
		}
	}
	first := lastToken(t, mailer)

	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"New@example.test","role":"author"}`); status != http.StatusConflict {
		t.Fatalf("second invite for a pending email = %d, want 409", status)
	}

	id := created.Data.ID.String()
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites/"+id+"/resend", adminToken, ""); status != http.StatusOK {
		t.Fatalf("resend = %d %s", status, body)
	}
	runInviteJobs(t, pool, mailer)
	if len(mailer.sent) != 2 {
		t.Fatalf("resend sent %d mails in all, want 2", len(mailer.sent))
	}
	second := lastToken(t, mailer)
	if status, _ := lookup(t, app, first); status != http.StatusNotFound {
		t.Fatalf("lookup with the first link after resend = %d, want 404", status)
	}
	if status, got := lookup(t, app, second); status != http.StatusOK || got.Data.Email != "new@example.test" {
		t.Fatalf("lookup with the resent link = %d %+v", status, got)
	}

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/invites/"+id+"/link", adminToken, "")
	copied := decodeInvite(t, body)
	if status != http.StatusOK || copied.Data.Link == "" {
		t.Fatalf("new link = %d %s", status, body)
	}
	if runInviteJobs(t, pool, mailer); len(mailer.sent) != 2 {
		t.Fatalf("copying a link sent mail")
	}
	if status, _ := lookup(t, app, second); status != http.StatusNotFound {
		t.Fatalf("lookup with the resent link after a new link = %d, want 404", status)
	}
	third := inviteLink.FindStringSubmatch(copied.Data.Link)[1]

	if status, _ := request(t, app, http.MethodDelete, "/api/v1/admin/invites/"+id, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("revoke = %d, want 204", status)
	}
	if status, got := lookup(t, app, third); status != http.StatusGone || got.State != "revoked" {
		t.Fatalf("lookup after revoke = %d state %q, want 410 revoked", status, got.State)
	}
	before := userCount(t, pool)
	if status, _ := accept(t, app, third, "a long strong passphrase"); status != http.StatusGone || userCount(t, pool) != before {
		t.Fatalf("accept after revoke = %d, users %d -> %d", status, before, userCount(t, pool))
	}
}

func TestInviteCopiedLinkAccept(t *testing.T) {
	app, pool := inviteApp(t)

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"other@example.test","role":"editor","can_publish":false,"send_email":false,"expires_in_days":3}`)
	created := decodeInvite(t, body)
	if status != http.StatusCreated || created.Data.EmailStatus != "not_sent" {
		t.Fatalf("create = %d %s", status, body)
	}
	if d := time.Until(created.Data.ExpiresAt); d < 3*24*time.Hour-time.Minute || d > 3*24*time.Hour+time.Minute {
		t.Fatalf("expires in %v, want 3 days", d)
	}
	match := inviteLink.FindStringSubmatch(created.Data.Link)
	if match == nil {
		t.Fatalf("link = %q", created.Data.Link)
	}
	token := match[1]
	var jobs int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'invite_mail'`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("invite jobs = %d (%v), want none", jobs, err)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/invites?limit=500", adminToken, "")
	if status != http.StatusOK || bytes.Contains(body, []byte(token)) || bytes.Contains(body, []byte(`"link"`)) {
		t.Fatalf("list = %d %s, want no link or token", status, body)
	}
	var list struct {
		Data   []json.RawMessage `json:"data"`
		Counts struct{ People, Invites int }
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Counts.People != 1 || list.Counts.Invites != 1 {
		t.Fatalf("list = %s, want one invite, one person, one pending invite", body)
	}

	if status, _ := lookup(t, app, strings.Repeat("ab", 32)); status != http.StatusNotFound {
		t.Fatalf("lookup with a made-up token = %d, want 404", status)
	}
	status, got := lookup(t, app, token)
	if status != http.StatusOK || got.Data.Email != "other@example.test" || got.Data.Role != "editor" || got.Data.InvitedBy != "Test" {
		t.Fatalf("lookup = %d %+v", status, got)
	}

	before := userCount(t, pool)
	for _, password := range []string{"password123", "short"} {
		status, got := accept(t, app, token, password)
		if status != http.StatusUnprocessableEntity || len(got.Errors) != 1 || got.Errors[0].Field != "password" {
			t.Fatalf("accept with %q = %d %+v, want 422 on password", password, status, got)
		}
	}
	if userCount(t, pool) != before {
		t.Fatal("a refused accept created a user")
	}
	if status, _ := accept(t, app, token, "a long strong passphrase"); status != http.StatusCreated {
		t.Fatalf("accept = %d, want 201", status)
	}
	var role, locale string
	var canPublish bool
	if err := pool.QueryRow(t.Context(), `SELECT u.role, u.can_publish, p.admin_locale FROM users u
		JOIN user_preferences p ON p.user_id = u.id WHERE u.email = 'other@example.test'`).Scan(&role, &canPublish, &locale); err != nil {
		t.Fatal(err)
	}
	if role != "editor" || canPublish || locale != "en" {
		t.Fatalf("new user role %q can_publish %v locale %q, want editor false en", role, canPublish, locale)
	}
	if r := login(t, app, "other@example.test", "a long strong passphrase"); r.StatusCode != http.StatusOK {
		t.Fatalf("sign in as the new user = %d", r.StatusCode)
	}
	if status, got := lookup(t, app, token); status != http.StatusGone || got.State != "used" {
		t.Fatalf("lookup after accept = %d %q, want 410 used", status, got.State)
	}
	if status, _ := accept(t, app, token, "another strong passphrase"); status != http.StatusGone {
		t.Fatalf("second accept = %d, want 410", status)
	}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"other@example.test","role":"author","send_email":false}`); status != http.StatusConflict {
		t.Fatalf("invite for an existing user = %d, want 409", status)
	}
}

func TestInviteListFiltersByStatus(t *testing.T) {
	app, pool := inviteApp(t)
	for _, email := range []string{"pending@example.test", "used@example.test", "revoked@example.test", "expired@example.test"} {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
			`{"email":"`+email+`","role":"author","send_email":false}`)
		if status != http.StatusCreated {
			t.Fatalf("create %s = %d %s", email, status, body)
		}
	}
	for _, closed := range []struct{ email, sql string }{
		{"used@example.test", `UPDATE user_invites SET used_at = now() WHERE email = $1`},
		{"revoked@example.test", `UPDATE user_invites SET revoked_at = now() WHERE email = $1`},
		{"expired@example.test", `UPDATE user_invites SET expires_at = now() - interval '1 minute' WHERE email = $1`},
	} {
		if _, err := pool.Exec(t.Context(), closed.sql, closed.email); err != nil {
			t.Fatalf("close %s: %v", closed.email, err)
		}
	}

	for _, tc := range []struct{ status, wantEmail string }{
		{"pending", "pending@example.test"},
		{"used", "used@example.test"},
		{"revoked", "revoked@example.test"},
		{"expired", "expired@example.test"},
	} {
		status, body := request(t, app, http.MethodGet, "/api/v1/admin/invites?status="+tc.status, adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("status=%s = %d %s, want 200", tc.status, status, body)
		}
		var list struct {
			Data []struct {
				Email  string `json:"email"`
				Status string `json:"status"`
			} `json:"data"`
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatalf("decode status=%s: %v", tc.status, err)
		}
		if len(list.Data) != 1 {
			t.Fatalf("status=%s rows = %+v, want only %s", tc.status, list.Data, tc.wantEmail)
		}
		if list.Data[0].Email != tc.wantEmail || list.Data[0].Status != tc.status || list.Total != 1 {
			t.Errorf("status=%s row = %+v total %d, want %s with total 1", tc.status, list.Data[0], list.Total, tc.wantEmail)
		}
	}

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/invites?status=archived", adminToken, "")
	var problem struct {
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Fatalf("decode unknown status problem: %v", err)
	}
	if status != http.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != "status" {
		t.Errorf("status=archived = %d %s, want 422 on status", status, body)
	}
}

func TestInviteValidationExpiryAndGuards(t *testing.T) {
	app, pool := inviteApp(t)
	for _, tc := range []struct{ body, field string }{
		{`{"email":"a@example.test","role":"editor","expires_in_days":0}`, "expires_in_days"},
		{`{"email":"a@example.test","role":"editor","expires_in_days":31}`, "expires_in_days"},
		{`{"email":"a@example.test","role":"owner"}`, "role"},
	} {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken, tc.body)
		got := decodeInvite(t, body)
		if status != http.StatusUnprocessableEntity || len(got.Errors) != 1 || got.Errors[0].Field != tc.field {
			t.Errorf("%s = %d %s, want 422 on %s", tc.body, status, body, tc.field)
		}
	}

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"late@example.test","role":"author","send_email":false}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	token := inviteLink.FindStringSubmatch(decodeInvite(t, body).Data.Link)[1]
	if _, err := pool.Exec(t.Context(), `UPDATE user_invites SET expires_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if status, got := lookup(t, app, token); status != http.StatusGone || got.State != "expired" {
		t.Fatalf("lookup of an expired invite = %d %q, want 410 expired", status, got.State)
	}
	before := userCount(t, pool)
	if status, _ := accept(t, app, token, "a long strong passphrase"); status != http.StatusGone || userCount(t, pool) != before {
		t.Fatalf("accept of an expired invite = %d", status)
	}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"late@example.test","role":"author","send_email":false}`); status != http.StatusCreated {
		t.Fatalf("invite after the earlier one expired = %d, want 201", status)
	}

	editor, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/invites"},
		{http.MethodPost, "/api/v1/admin/invites"},
		{http.MethodPost, "/api/v1/admin/invites/" + id + "/resend"},
		{http.MethodPost, "/api/v1/admin/invites/" + id + "/link"},
		{http.MethodDelete, "/api/v1/admin/invites/" + id},
	} {
		if status, _ := request(t, app, r.method, r.path, editor, `{"email":"x@example.test","role":"author"}`); status != http.StatusForbidden {
			t.Errorf("editor %s %s = %d, want 403", r.method, r.path, status)
		}
	}
}

type refusingMailer struct{}

func (refusingMailer) Send(context.Context, auth.Mail) error { return errors.New("connection refused") }

func TestInviteMailFailureAndMissingDelivery(t *testing.T) {
	app, pool := inviteApp(t)
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken, `{"email":"bounce@example.test","role":"author"}`)
	id := decodeInvite(t, body).Data.ID
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	queued := takeInviteJobs(t, pool)
	if len(queued) != 1 || queued[0].InviteID != id {
		t.Fatalf("queued invite jobs = %+v, want one for %s", queued, id)
	}
	worker := auth.NewInviteWorker(pool, refusingMailer{}, "https://admin.example/")
	job := &river.Job[auth.InviteMailArgs]{JobRow: &rivertype.JobRow{}, Args: queued[0]}
	job.MaxAttempts = job.Args.InsertOpts().MaxAttempts
	var emailStatus string
	for _, attempt := range []int{1, job.MaxAttempts} {
		job.Attempt = attempt
		if err := worker.Work(t.Context(), job); err == nil {
			t.Fatalf("attempt %d with a refusing mailer succeeded", attempt)
		}
		want := "queued"
		if attempt == job.MaxAttempts {
			want = "failed"
		}
		if err := pool.QueryRow(t.Context(), `SELECT email_status FROM user_invites WHERE id = $1`, id).Scan(&emailStatus); err != nil || emailStatus != want {
			t.Fatalf("email_status after attempt %d = %q (%v), want %s", attempt, emailStatus, err, want)
		}
	}

	noMail, _ := newApp(t, func(d *httpapi.Deps) { d.Auth.SetEmailJobs(nil) })
	if status, _ := request(t, noMail, http.MethodPost, "/api/v1/admin/invites", adminToken, `{"email":"x@example.test","role":"author"}`); status != http.StatusServiceUnavailable {
		t.Fatalf("emailed invite without delivery = %d, want 503", status)
	}
}

func TestInviteTokensAreNeverStored(t *testing.T) {
	app, pool := inviteApp(t)
	mailer := &recordingMailer{}
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"copied@example.test","role":"author","send_email":false}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	tokens := []string{inviteLink.FindStringSubmatch(decodeInvite(t, body).Data.Link)[1]}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"mailed@example.test","role":"author"}`); status != http.StatusCreated {
		t.Fatalf("create emailed = %d", status)
	}
	var args string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(args::text, ' ') FROM river_job WHERE kind = 'invite_mail'`).Scan(&args); err != nil {
		t.Fatal(err)
	}
	runInviteJobs(t, pool, mailer)
	tokens = append(tokens, lastToken(t, mailer))

	var table string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(i::text, ' ') FROM user_invites i`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		if strings.Contains(table, token) || strings.Contains(args, token) {
			t.Errorf("plaintext token %s is stored", token)
		}
		hash := auth.HashToken(token)
		var found bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM user_invites WHERE token_hash = $1)`, hash[:]).Scan(&found); err != nil || !found {
			t.Errorf("token %s has no stored hash (%v)", token, err)
		}
	}
}

// resendDuringSend resends the invite while its mail job is still talking to
// the mail server, and then fails, like an SMTP host that times out.
type resendDuringSend struct {
	t   *testing.T
	app *fiber.App
	id  uuid.UUID
}

func (m resendDuringSend) Send(context.Context, auth.Mail) error {
	if status, body := request(m.t, m.app, http.MethodPost, "/api/v1/admin/invites/"+m.id.String()+"/resend", adminToken, ""); status != http.StatusOK {
		m.t.Errorf("resend during send = %d %s", status, body)
	}
	return errors.New("connection timed out")
}

func TestInviteResendDuringFailingLastAttemptIsStillSent(t *testing.T) {
	app, pool := inviteApp(t)
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken, `{"email":"slow@example.test","role":"author"}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	id := decodeInvite(t, body).Data.ID
	queued := takeInviteJobs(t, pool)
	if len(queued) != 1 {
		t.Fatalf("queued invite jobs = %d, want 1", len(queued))
	}
	old := &river.Job[auth.InviteMailArgs]{JobRow: &rivertype.JobRow{}, Args: queued[0]}
	old.MaxAttempts = old.Args.InsertOpts().MaxAttempts
	old.Attempt = old.MaxAttempts
	worker := auth.NewInviteWorker(pool, resendDuringSend{t: t, app: app, id: id}, "https://admin.example/")
	if err := worker.Work(t.Context(), old); err == nil {
		t.Fatal("the old job's last attempt succeeded")
	}
	var emailStatus string
	if err := pool.QueryRow(t.Context(), `SELECT email_status FROM user_invites WHERE id = $1`, id).Scan(&emailStatus); err != nil || emailStatus != "queued" {
		t.Fatalf("email_status after the old job failed = %q (%v), want queued for the resend", emailStatus, err)
	}

	mailer := &recordingMailer{}
	runInviteJobs(t, pool, mailer)
	if len(mailer.sent) != 1 {
		t.Fatalf("resend sent %d emails, want 1", len(mailer.sent))
	}
	if status, _ := lookup(t, app, lastToken(t, mailer)); status != http.StatusOK {
		t.Fatalf("lookup of the resent link = %d, want 200", status)
	}
	if err := pool.QueryRow(t.Context(), `SELECT email_status FROM user_invites WHERE id = $1`, id).Scan(&emailStatus); err != nil || emailStatus != "sent" {
		t.Fatalf("email_status after the resend = %q (%v), want sent", emailStatus, err)
	}
}

func TestInviteOpenRoutesNeedCSRFHeader(t *testing.T) {
	app, _ := inviteApp(t)
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"csrf@example.test","role":"author","send_email":false}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	token := inviteLink.FindStringSubmatch(decodeInvite(t, body).Data.Link)[1]
	for _, path := range []string{"/api/v1/admin/invite/lookup", "/api/v1/admin/invite/accept"} {
		r := cookieRequest(t, app, http.MethodPost, path, "", false,
			`{"token":"`+token+`","name":"Forged","password":"a strong passphrase here"}`)
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("%s without the CSRF header = %d, want 403", path, r.StatusCode)
		}
	}
	if status, _ := lookup(t, app, token); status != http.StatusOK {
		t.Fatalf("lookup with the CSRF header = %d, want 200", status)
	}
}
