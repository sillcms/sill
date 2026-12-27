package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/testdb"
)

const mailgunSecret = "mailgun-signing-key-of-a-test"

func newReportApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *emailsettings.Store, *sentMail) {
	t.Helper()
	mail := &sentMail{}
	var store *emailsettings.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = emailsettings.NewStore(d.Pool, emailsettings.Config{
			Driver: "smtp", From: "noreply@example.com", AdminURL: adminURL,
			WebhookSecrets: map[string]logging.Secret{email.Mailgun.Key: mailgunSecret},
		}, mail)
		d.Email = store
	})
	return app, pool, store, mail
}

// mailgunReport is a permanent failure signed with secret at a time.
func mailgunReport(secret string, at time.Time, id, recipient, messageID string) string {
	seconds := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(seconds + "token"))
	return fmt.Sprintf(`{"signature":{"timestamp":%q,"token":"token","signature":%q},"event-data":{"event":"failed","severity":"permanent","id":%q,
		"recipient":%q,"message":{"headers":{"message-id":%q}},"delivery-status":{"message":"550 5.1.1 No such user"}}}`,
		seconds, hex.EncodeToString(mac.Sum(nil)), id, recipient, messageID)
}

func TestMailReportsAreTakenOnlyWithASignature(t *testing.T) {
	app, pool, store, mail := newReportApp(t)
	if err := store.Send(t.Context(), email.Message{To: "ana@example.com", Key: "invite"}); err != nil {
		t.Fatal(err)
	}
	id, now := mail.messages[0].MessageID, time.Now()
	stored := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM mail_reports) + (SELECT count(*) FROM marked_addresses)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	good := mailgunReport(mailgunSecret, now, "evt_1", "ana@example.com", id)
	const refused = "the request was refused"
	for _, tc := range []struct {
		name, provider, body string
		status               int
		answer               string
	}{
		{"no signature", "mailgun", `{"event-data":{"event":"failed"}}`, http.StatusUnauthorized, refused},
		{"no body", "mailgun", "", http.StatusUnauthorized, refused},
		{"a wrong signature", "mailgun", mailgunReport("another-signing-key", now, "evt_1", "ana@example.com", id), http.StatusUnauthorized, refused},
		{"an old signature", "mailgun", mailgunReport(mailgunSecret, now.Add(-5*time.Minute-5*time.Second), "evt_1", "ana@example.com", id), http.StatusUnauthorized, refused},
		{"a provider without a secret", "resend", good, http.StatusNotFound, "not found"},
		{"an unknown provider", "postmark", good, http.StatusNotFound, "not found"},
		{"more than 64 KB", "mailgun", good + strings.Repeat(" ", 64<<10), http.StatusRequestEntityTooLarge, "too large"},
		{"an address Sill has no mail for", "mailgun", mailgunReport(mailgunSecret, now, "evt_2", "eve@example.com", id), http.StatusOK, "OK"},
	} {
		status, out := request(t, app, http.MethodPost, emailsettings.WebhookPath+tc.provider, "", tc.body)
		if status != tc.status || !strings.Contains(string(out), tc.answer) || strings.Contains(string(out), "example.com") {
			t.Errorf("%s: %d %s, want %d %q", tc.name, status, out, tc.status, tc.answer)
		}
		if n := stored(); n != 0 {
			t.Fatalf("%s: stored %d rows, want none", tc.name, n)
		}
	}
	// Routing ignores case and a slash at the end, so the limit does too.
	for _, path := range []string{"/API/v1/admin/integrations/email/webhooks/mailgun", "/api/v1/admin/integrations/email/WebHooks/mailgun/"} {
		if status, out := request(t, app, http.MethodPost, path, "", `{}`); status != http.StatusUnauthorized {
			t.Fatalf("%s = %d %s, want the webhook's 401", path, status, out)
		}
		if status, out := request(t, app, http.MethodPost, path, "", good+strings.Repeat(" ", 64<<10)); status != http.StatusRequestEntityTooLarge {
			t.Errorf("more than 64 KB to %s = %d %s, want 413", path, status, out)
		}
	}
	// The limit is on what was sent, so a compressed report is not unpacked.
	var packed bytes.Buffer
	pack := gzip.NewWriter(&packed)
	if _, err := pack.Write([]byte(good)); err != nil {
		t.Fatal(err)
	}
	if err := pack.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, emailsettings.WebhookPath+"mailgun", &packed)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if n := stored(); resp.StatusCode != http.StatusUnauthorized || n != 0 {
		t.Errorf("a compressed report = %d, stored %d rows, want 401 and none", resp.StatusCode, n)
	}

	// The answer is the same as for an unknown address, and the second time too.
	for range 2 {
		if status, out := request(t, app, http.MethodPost, emailsettings.WebhookPath+"mailgun", "", good); status != http.StatusOK || string(out) != "OK" {
			t.Errorf("a signed report = %d %s, want 200 OK", status, out)
		}
		if n := stored(); n != 2 {
			t.Errorf("stored %d rows, want one report and one mark", n)
		}
	}
	list := okData[[]emailsettings.Failure](t, http.StatusOK, get(t, app, emailBase+"/failures"))
	if len(list) != 1 || !list[0].Returned || list[0].Name != "Invitation" || list[0].Reason != "550 5.1.1 No such user" {
		t.Errorf("not delivered = %+v, want the returned invitation", list)
	}
}

func get(t *testing.T, app *fiber.App, path string) []byte {
	t.Helper()
	status, out := request(t, app, http.MethodGet, path, adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, status, out)
	}
	return out
}

func TestMailReportsAreLimitedPerClient(t *testing.T) {
	app, _, _, _ := newReportApp(t)
	for i := range 301 {
		want := http.StatusUnauthorized
		if i == 300 {
			want = http.StatusTooManyRequests
		}
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, emailsettings.WebhookPath+"mailgun", strings.NewReader(`{}`)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("request %d = %d, want %d", i+1, resp.StatusCode, want)
		}
	}
}

func mark(t *testing.T, pool *pgxpool.Pool, address string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO marked_addresses (id, address, kind, reason) VALUES ($1, $2, 'returned', 'No such user')`, id, address); err != nil {
		t.Fatal(err)
	}
	return id
}

func marked(t *testing.T, pool *pgxpool.Pool) (list []string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT ARRAY(SELECT address FROM marked_addresses ORDER BY address)`).Scan(&list); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestOnlyAdministratorsSeeAndRemoveMarks(t *testing.T) {
	app, pool, _, _ := newReportApp(t)
	store := auth.NewStore(pool)
	admin := testdb.User(t, pool, "administrator")
	id := mark(t, pool, "ana@example.com")
	const marks = emailBase + "/marks"
	scope := func(scopes ...string) string {
		return issue(t, store, admin, auth.NewToken{Name: "scoped", Scopes: scopes})
	}
	callers := map[string]struct {
		token     string
		see, take int
	}{
		"nobody":                          {"", http.StatusUnauthorized, http.StatusUnauthorized},
		"a token without settings:manage": {scope("users:manage", "integrations:read"), http.StatusForbidden, http.StatusForbidden},
		"a token with settings:manage":    {scope("settings:manage"), http.StatusOK, http.StatusForbidden},
	}
	for _, role := range []string{"editor", "author", "contributor"} {
		callers[role] = struct {
			token     string
			see, take int
		}{issue(t, store, testdb.User(t, pool, role), auth.NewToken{Name: role}), http.StatusForbidden, http.StatusForbidden}
	}
	for who, c := range callers {
		if status, out := request(t, app, http.MethodGet, marks, c.token, ""); status != c.see || strings.Contains(string(out), "ana@") {
			t.Errorf("%s: GET = %d %s, want %d", who, status, out, c.see)
		}
		if status, _ := request(t, app, http.MethodDelete, marks+"/"+id.String(), c.token, ""); status != c.take {
			t.Errorf("%s: DELETE = %d, want %d", who, status, c.take)
		}
	}
	if got := marked(t, pool); len(got) != 1 {
		t.Fatalf("marks after the refused calls = %v, want one", got)
	}
	if list := dataOf[[]emailsettings.Mark](t, get(t, app, marks)); len(list) != 1 || list[0].ID != id || list[0].Address == nil || *list[0].Address != "ana@example.com" || list[0].Kind != "returned" || list[0].Reason != "No such user" {
		t.Errorf("marks = %+v", list)
	}
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if status, out := request(t, app, http.MethodDelete, marks+"/"+id.String(), adminToken, ""); status != want {
			t.Errorf("administrator: DELETE = %d %s, want %d", status, out, want)
		}
	}
	if got := marked(t, pool); len(got) != 0 {
		t.Errorf("marks after the removal = %v, want none", got)
	}
}

// Only user managers see emails, and the provider's words can repeat one.
func TestAddressesAreOnlyForWhoManagesUsers(t *testing.T) {
	app, pool, store, mail := newReportApp(t)
	if err := store.Send(t.Context(), email.Message{To: "ana@example.com", Key: "invite"}); err != nil {
		t.Fatal(err)
	}
	report := strings.Replace(mailgunReport(mailgunSecret, time.Now(), "evt_1", "ana@example.com", mail.messages[0].MessageID), "No such user", "No such user ana@example.com", 1)
	if status, out := request(t, app, http.MethodPost, emailsettings.WebhookPath+"mailgun", "", report); status != http.StatusOK {
		t.Fatalf("report = %d %s", status, out)
	}
	tokens, admin := auth.NewStore(pool), testdb.User(t, pool, "administrator")
	scope := func(scopes ...string) string {
		return issue(t, tokens, admin, auth.NewToken{Name: "scoped", Scopes: scopes})
	}
	for _, path := range []string{"/marks", "/failures"} {
		status, out := request(t, app, http.MethodGet, emailBase+path, scope("settings:manage"), "")
		if status != http.StatusOK || strings.Contains(string(out), "ana@example.com") || !strings.Contains(string(out), `"address":null`) || !strings.Contains(string(out), `"kind"`) {
			t.Errorf("GET %s without users:manage = %d %s, want the row without its address", path, status, out)
		}
		status, out = request(t, app, http.MethodGet, emailBase+path, scope("settings:manage", "users:manage"), "")
		if status != http.StatusOK || !strings.Contains(string(out), `"address":"ana@example.com"`) || !strings.Contains(string(out), "No such user ana@example.com") {
			t.Errorf("GET %s with users:manage = %d %s, want the address and the reason", path, status, out)
		}
	}
	// Otherwise the filter would tell whether an address is marked.
	if status, out := request(t, app, http.MethodGet, emailBase+"/marks?address=ana@example.com", scope("settings:manage"), ""); status != http.StatusForbidden {
		t.Errorf("the filter without users:manage = %d %s, want 403", status, out)
	}
}

func TestMarksAreFilteredByAddress(t *testing.T) {
	app, pool, _, _ := newReportApp(t)
	mark(t, pool, "ana@example.com")
	mark(t, pool, "bana@example.com")
	for address, want := range map[string]int{"": 2, "Ana@Example.com": 1, "eve@example.com": 0} {
		list := dataOf[[]emailsettings.Mark](t, get(t, app, emailBase+"/marks?address="+address))
		if len(list) != want {
			t.Errorf("marks of %q = %d, want %d", address, len(list), want)
		}
	}
}

func TestTheUsersListShowsAMarkWhateverItsCase(t *testing.T) {
	app, pool, _, _ := newReportApp(t)
	ana, bob := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET email = 'Ana@Example.com' WHERE id = $1`, ana); err != nil {
		t.Fatal(err)
	}
	mark(t, pool, "ana@example.com")
	marks := map[uuid.UUID]*string{}
	for _, u := range dataOf[[]auth.DirectoryUser](t, get(t, app, "/api/v1/admin/users")) {
		marks[u.ID] = u.EmailMark
	}
	if marks[ana] == nil || *marks[ana] != "returned" || marks[bob] != nil {
		t.Errorf("marks in the users list = %v, want one for %s only", marks, ana)
	}
}

func TestAMarkGoesAwayWithAConfirmedNewAddress(t *testing.T) {
	t.Run("nobody else has the old address", func(t *testing.T) { confirmNewAddress(t, false) })
	t.Run("another user has it in capitals", func(t *testing.T) { confirmNewAddress(t, true) })
}

func confirmNewAddress(t *testing.T, shared bool) {
	t.Helper()
	app, pool, _, _ := newReportApp(t)
	_, old, session := passwordUser(t, app, pool, auth.RoleEditor)
	want := []string{"other@example.test"}
	if shared {
		want = append(want, old)
		slices.Sort(want)
		if _, err := pool.Exec(t.Context(), `UPDATE users SET email = upper($2) WHERE id = $1`, testdb.User(t, pool, "author"), old); err != nil {
			t.Fatal(err)
		}
	}
	for _, address := range []string{old, "new@example.test", "other@example.test"} {
		mark(t, pool, address)
	}
	if status, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/session/email-change", session, `{"new_email":"new@example.test","current_password":"`+sessionPassword+`"}`); status != http.StatusAccepted {
		t.Fatalf("request = %d %s", status, out)
	}
	mailer := &recordingMailer{}
	runEmailJobs(t, pool, mailer)
	if got := marked(t, pool); len(got) != 3 {
		t.Fatalf("marks before the confirmation = %v, want all three", got)
	}
	for _, m := range mailer.sent {
		if m.To != "new@example.test" {
			continue
		}
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/email-change/confirm", "", true, `{"token":"`+linkToken(t, m)+`"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirm = %d", resp.StatusCode)
		}
	}
	if got := marked(t, pool); !slices.Equal(got, want) {
		t.Errorf("marks after the confirmation = %v, want %v", got, want)
	}
}

func TestAMarkGoesAwayWithTheUser(t *testing.T) {
	app, pool, _, _ := newReportApp(t)
	ana, bob := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	for _, sql := range []string{
		`UPDATE users SET email = 'Ana@Example.com' WHERE id = $1`,
		`INSERT INTO email_changes (user_id, new_email, expires_at) VALUES ($1, 'ana.new@example.com', now())`,
	} {
		if _, err := pool.Exec(t.Context(), sql, ana); err != nil {
			t.Fatal(err)
		}
	}
	for _, address := range []string{"ana@example.com", "ana.new@example.com", "other@example.com"} {
		mark(t, pool, address)
	}
	remove := func(id uuid.UUID) {
		t.Helper()
		if status, out := request(t, app, http.MethodDelete, "/api/v1/admin/users/"+id.String(), adminToken, ""); status != http.StatusNoContent {
			t.Fatalf("delete = %d %s", status, out)
		}
	}
	// Somebody else's request that has expired keeps no mark.
	if _, err := pool.Exec(t.Context(), `INSERT INTO email_changes (user_id, new_email, expires_at) VALUES ($1, 'ana.new@example.com', now() - interval '1 day')`, testdb.User(t, pool, "editor")); err != nil {
		t.Fatal(err)
	}
	remove(ana)
	if got, want := marked(t, pool), []string{"other@example.com"}; !slices.Equal(got, want) {
		t.Errorf("marks after the user was deleted = %v, want %v", got, want)
	}

	// Another user has the first address, and a third one is moving to the second.
	mark(t, pool, "ana@example.com")
	mark(t, pool, "moving@example.com")
	cem := testdb.User(t, pool, "editor")
	for id, sql := range map[uuid.UUID]string{
		bob: `WITH pending AS (INSERT INTO email_changes (user_id, new_email, expires_at) VALUES ($1, 'moving@example.com', now() + interval '1 day'))
			UPDATE users SET email = 'ANA@example.com' WHERE id = $1`,
		cem: `INSERT INTO email_changes (user_id, new_email, expires_at) VALUES ($1, 'Moving@example.com', now() + interval '1 day')`,
	} {
		if _, err := pool.Exec(t.Context(), sql, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET email = 'ana@example.com' WHERE id = $1`, testdb.User(t, pool, "author")); err != nil {
		t.Fatal(err)
	}
	remove(bob)
	if got, want := marked(t, pool), []string{"ana@example.com", "moving@example.com", "other@example.com"}; !slices.Equal(got, want) {
		t.Errorf("marks that others still need = %v, want %v", got, want)
	}
}

// Every mail runs through the job that sends it, to an address that is marked.
func TestAMarkStopsNotificationsButNoMailAboutAccess(t *testing.T) {
	_, pool, store, mail := newEmailApp(t)
	jobs := queuedMail(t, pool, store)
	if _, err := pool.Exec(t.Context(), `INSERT INTO marked_addresses (id, address, kind, reason)
		SELECT gen_random_uuid(), address, 'returned', '' FROM (SELECT lower(email) AS address FROM users
			UNION SELECT unnest(ARRAY['new@example.com', 'sam.new@example.com', 'old@example.com'])) AS everyone`); err != nil {
		t.Fatal(err)
	}
	stopped := []string{"token.expiring", "invite.renewal_requested", "drafts.digest"}
	for key, job := range jobs {
		mail.messages = nil
		if err := job(); err != nil {
			t.Errorf("%s: %v", key, err)
		}
		want := 1
		if slices.Contains(stopped, key) {
			want = 0
		}
		if len(mail.messages) != want {
			t.Errorf("%s: %d mails to a marked address, want %d", key, len(mail.messages), want)
		}
	}
	var states []string
	if err := pool.QueryRow(t.Context(), `SELECT ARRAY(SELECT status FROM draft_digests)`).Scan(&states); err != nil || !slices.Equal(states, []string{"skipped"}) {
		t.Errorf("digest = %v, %v, want it skipped and not tried again", states, err)
	}
}
