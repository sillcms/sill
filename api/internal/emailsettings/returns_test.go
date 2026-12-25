package emailsettings

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
	"gocms/api/internal/logging"
	"gocms/api/internal/testdb"
)

const (
	resendSecret  = logging.Secret("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	mailgunSecret = logging.Secret("mailgun-signing-key-of-a-test")
	noSuchUser    = "550 5.1.1 No such user"
)

func reportConfig() Config {
	cfg := testConfig
	cfg.WebhookSecrets = map[string]logging.Secret{email.Resend.Key: resendSecret, email.Mailgun.Key: mailgunSecret}
	return cfg
}

// fromResend gives s a signed report of a permanent bounce, or of a complaint for
// kind "spam".
func fromResend(t *testing.T, s *Store, id, kind, recipient, messageID string) error {
	t.Helper()
	event := `"email.bounced"`
	if kind == email.ReportSpam {
		event = `"email.complained"`
	}
	body := fmt.Sprintf(`{"type":%s,"data":{"message_id":"<%s>","to":[%q],"bounce":{"type":"Permanent","message":%q}}}`, event, messageID, recipient, noSuchUser)
	key, err := email.ResendKey(resendSecret)
	if err != nil {
		t.Fatal(err)
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + at + "." + body))
	headers := map[string]string{"svix-id": id, "svix-timestamp": at, "svix-signature": "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))}
	return s.TakeReport(t.Context(), "resend", func(name string) string { return headers[name] }, []byte(body))
}

func fromMailgun(t *testing.T, s *Store, id, recipient, messageID string) error {
	t.Helper()
	at := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(mailgunSecret))
	mac.Write([]byte(at + "token"))
	body := fmt.Sprintf(`{"signature":{"timestamp":%q,"token":"token","signature":%q},"event-data":{"event":"failed","severity":"permanent","id":%q,
		"recipient":%q,"message":{"headers":{"message-id":%q}},"delivery-status":{"message":%q}}}`,
		at, hex.EncodeToString(mac.Sum(nil)), id, recipient, messageID, noSuchUser)
	return s.TakeReport(t.Context(), "mailgun", nil, []byte(body))
}

// stored is every report and mark in the database, as text.
func stored(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	var list []string
	if err := pool.QueryRow(t.Context(), `SELECT ARRAY(
		SELECT 'report ' || r.kind || ' ' || m.mail_key || ' ' || m.to_address || ' ' || r.reason FROM mail_reports r JOIN sent_mails m USING (message_id)
		UNION ALL SELECT 'mark ' || kind || ' ' || address || ' ' || reason FROM marked_addresses ORDER BY 1)`).Scan(&list); err != nil {
		t.Fatal(err)
	}
	return list
}

func wantStored(t *testing.T, pool *pgxpool.Pool, after string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := stored(t, pool); !slices.Equal(got, want) {
		t.Errorf("after %s: stored %q, want %q", after, got, want)
	}
}

func TestAReturnedMailIsListedAndItsAddressMarked(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, reportConfig(), mailer)
	for _, m := range []email.Message{{To: "Ana@example.com", Key: "password_reset"}, {To: "ana@example.com", Key: "invite"}, {To: "bob@example.com", Key: "invite"}} {
		if err := s.Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	reset := mailer.sent[0].MessageID
	if reset == "" || reset == mailer.sent[1].MessageID || !strings.HasSuffix(reset, "@env.example") {
		t.Fatalf("message ids %q and %q, want two of the sender's domain", reset, mailer.sent[1].MessageID)
	}
	const report, mark = "report returned password_reset Ana@example.com " + noSuchUser, "mark returned ana@example.com " + noSuchUser

	// Mailgun passes on the id of the mail, so the report is about the first one.
	if err := fromMailgun(t, s, "evt_1", "ANA@example.com", reset); err != nil {
		t.Fatal(err)
	}
	wantStored(t, pool, "a report", report, mark)
	if err := fromMailgun(t, s, "evt_1", "ANA@example.com", reset); err != nil {
		t.Errorf("the same report again = %v, want no error", err)
	}
	if err := fromMailgun(t, s, "evt_2", "ANA@example.com", reset); err != nil {
		t.Errorf("another report about the same mail = %v, want no error", err)
	}
	wantStored(t, pool, "the same report twice", report, mark)

	list, err := s.Failures(t.Context(), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Returned || list[0].Retrying || list[0].Kind != "password_reset" || list[0].Name != "Password reset" ||
		list[0].Reason != noSuchUser || list[0].Address == nil || *list[0].Address != "Ana@example.com" || time.Since(list[0].FailedAt) > time.Minute {
		t.Errorf("not delivered = %+v, want the returned password reset", list)
	}

	marks, err := s.Marks(t.Context(), 50, 0)
	if err != nil || len(marks) != 1 || marks[0].Address != "ana@example.com" {
		t.Fatalf("marks = %+v, %v", marks, err)
	}
	if err := s.RemoveMark(t.Context(), marks[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMark(t.Context(), marks[0].ID); !errors.Is(err, ErrNotMarked) {
		t.Errorf("removing it again = %v, want ErrNotMarked", err)
	}
	// A provider can send a report again hours later.
	if err := fromMailgun(t, s, "evt_1", "ANA@example.com", reset); err != nil {
		t.Fatal(err)
	}
	wantStored(t, pool, "the first report again, without its mark", report)
}

// Resend may give a mail a Message-ID of its own, so the recipient decides.
func TestAReportWithoutSillsMessageIDIsAboutTheLatestMail(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, reportConfig(), mailer)
	for _, key := range []string{"invite", "password_reset", "two_factor_reset"} {
		if err := s.Send(t.Context(), email.Message{To: "ana@example.com", Key: key}); err != nil {
			t.Fatal(err)
		}
	}
	const second, reset, invite = "report returned two_factor_reset ana@example.com " + noSuchUser, "report returned password_reset ana@example.com " + noSuchUser, "report returned invite ana@example.com " + noSuchUser
	const mark = "mark returned ana@example.com " + noSuchUser
	send := func(id, messageID string) {
		t.Helper()
		if err := fromResend(t, s, id, email.ReportReturned, "Ana@Example.com", messageID); err != nil {
			t.Fatal(err)
		}
	}
	send("msg_1", "theirs-1@resend.example")
	wantStored(t, pool, "one report", second, mark)
	send("msg_1", "theirs-1@resend.example")
	wantStored(t, pool, "the same report twice", second, mark)
	send("msg_2", mailer.sent[0].MessageID)
	wantStored(t, pool, "a report with an id of Sill", second, invite, mark)
	send("msg_3", "theirs-2@resend.example")
	wantStored(t, pool, "a third report", second, invite, reset, mark)
	send("msg_4", "theirs-3@resend.example")
	wantStored(t, pool, "a report too many", second, invite, reset, mark)
}

func TestAComplaintMarksTheAddressButIsNoReturnedMail(t *testing.T) {
	pool := testdb.Open(t)
	s := NewStore(pool, reportConfig(), &recordingMailer{})
	if err := s.Send(t.Context(), email.Message{To: "ana@example.com", Key: "token.expiring"}); err != nil {
		t.Fatal(err)
	}
	if err := fromResend(t, s, "msg_1", email.ReportSpam, "ana@example.com", ""); err != nil {
		t.Fatal(err)
	}
	wantStored(t, pool, "a complaint", "report spam token.expiring ana@example.com ", "mark spam ana@example.com ")
	if list, err := s.Failures(t.Context(), 50, 0); err != nil || len(list) != 0 {
		t.Errorf("not delivered = %+v, %v, want nothing: the mail arrived", list, err)
	}
}

func TestAReportStoresNothingWithoutAMailOrASignature(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, reportConfig(), mailer)
	send := func(to string) string {
		t.Helper()
		if err := s.Send(t.Context(), email.Message{To: to, Key: "invite"}); err != nil {
			t.Fatal(err)
		}
		return mailer.sent[len(mailer.sent)-1].MessageID
	}
	ana := send("ana@example.com")
	old := send("old@example.com")
	if _, err := pool.Exec(t.Context(), `UPDATE sent_mails SET sent_at = now() - interval '31 days' WHERE message_id = $1`, old); err != nil {
		t.Fatal(err)
	}
	mailer.err = errors.New("smtp rcpt: 550")
	refused := sendUnsure(t, s, mailer, "refused@example.com")
	mailer.err = nil
	for name, report := range map[string]func() error{
		"an address Sill has no mail for":             func() error { return fromResend(t, s, "msg_1", email.ReportReturned, "eve@example.com", "") },
		"another recipient of a mail Sill sent":       func() error { return fromMailgun(t, s, "evt_1", "eve@example.com", ana) },
		"another program's mail to a known address":   func() error { return fromMailgun(t, s, "evt_2", "ana@example.com", "other@shop.example") },
		"a mail from more than 30 days ago":           func() error { return fromMailgun(t, s, "evt_3", "old@example.com", old) },
		"a mail that the mail server refused at once": func() error { return fromResend(t, s, "msg_2", email.ReportReturned, "refused@example.com", refused) },
	} {
		if err := report(); err != nil {
			t.Errorf("a report about %s = %v, want no error", name, err)
		}
		wantStored(t, pool, "a report about "+name)
	}

	header := func(string) string { return "" }
	body := []byte(`{"type":"email.complained","data":{"to":["ana@example.com"]}}`)
	if err := s.TakeReport(t.Context(), "resend", header, body); !errors.Is(err, email.ErrReportRefused) {
		t.Errorf("an unsigned report = %v, want ErrReportRefused", err)
	}
	if err := s.TakeReport(t.Context(), "postmark", header, body); !errors.Is(err, ErrNoWebhook) {
		t.Errorf("an unknown provider = %v, want ErrNoWebhook", err)
	}
	cfg := reportConfig()
	delete(cfg.WebhookSecrets, "resend")
	if err := fromResend(t, NewStore(pool, cfg, mailer), "msg_3", email.ReportReturned, "ana@example.com", ana); !errors.Is(err, ErrNoWebhook) {
		t.Errorf("a provider without a secret = %v, want ErrNoWebhook", err)
	}
	wantStored(t, pool, "refused reports")
}

// sendUnsure sends a mail for which the mailer returns an error, and returns its id.
func sendUnsure(t *testing.T, s *Store, mailer *recordingMailer, to string) string {
	t.Helper()
	if err := s.Send(t.Context(), email.Message{To: to, Key: "invite"}); err == nil {
		t.Fatal("the mail server took the mail")
	}
	return mailer.sent[len(mailer.sent)-1].MessageID
}

// A mail whose delivery is not certain may have gone out, and so can come back.
func TestAMailWithoutAnAnswerCanStillComeBack(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{err: fmt.Errorf("smtp data end: %w", email.ErrUnconfirmed)}
	s := NewStore(pool, reportConfig(), mailer)
	id := sendUnsure(t, s, mailer, "ana@example.com")
	if err := fromMailgun(t, s, "evt_1", "ana@example.com", id); err != nil {
		t.Fatal(err)
	}
	wantStored(t, pool, "its report", "report returned invite ana@example.com "+noSuchUser, "mark returned ana@example.com "+noSuchUser)
}

func TestNotificationsAreNotSentToAMarkedAddress(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, testConfig, mailer)
	if _, err := pool.Exec(t.Context(), `INSERT INTO marked_addresses (id, address, kind, reason) VALUES ($1, 'ana@example.com', 'returned', '')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]error{"token.expiring": email.ErrAddressMarked, "password_reset": nil, "sign_in.suspicious": nil, "": nil} {
		mailer.sent = nil
		if err := s.Send(t.Context(), email.Message{To: "Ana@example.com", Key: key}); !errors.Is(err, want) || len(mailer.sent) == 0 != (want != nil) {
			t.Errorf("mail %q to a marked address = %v, %d sent, want %v", key, err, len(mailer.sent), want)
		}
	}
	if err := s.Send(t.Context(), email.Message{To: "bob@example.com", Key: "token.expiring"}); err != nil {
		t.Errorf("a notification to another address = %v", err)
	}
}

// Whom Sill mails is kept only for a provider that can report on it.
func TestSentMailsAreKeptOnlyForAWebhook(t *testing.T) {
	pool := testdb.Open(t)
	sent := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM sent_mails`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	m := email.Message{To: "ana@example.com", Key: "invite"}
	if err := NewStore(pool, testConfig, &recordingMailer{}).Send(t.Context(), m); err != nil || sent() != 0 {
		t.Errorf("without a webhook: %v, %d mails kept, want 0", err, sent())
	}
	s := NewStore(pool, reportConfig(), &recordingMailer{})
	if err := s.Send(t.Context(), m); err != nil || sent() != 1 {
		t.Errorf("with a webhook: %v, %d mails kept, want 1", err, sent())
	}
	if _, err := pool.Exec(t.Context(), `UPDATE sent_mails SET sent_at = now() - interval '29 days'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		t.Helper()
		if err := NewCleanupWorker(pool).Work(t.Context(), &river.Job[CleanupArgs]{}); err != nil {
			t.Fatal(err)
		}
	}
	if clean(); sent() != 2 {
		t.Errorf("after 29 days %d mails are kept, want 2", sent())
	}
	if _, err := pool.Exec(t.Context(), `UPDATE sent_mails SET sent_at = sent_at - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	if clean(); sent() != 1 {
		t.Errorf("after 31 days %d mails are kept, want only the newer one", sent())
	}
}

// The mail server refuses the saved sender, so the mail goes out with another id.
func TestAReturnedMailFromTheFallbackSenderIsFound(t *testing.T) {
	pool := testdb.Open(t)
	server, smtp := startMailServer(t)
	s := NewStore(pool, reportConfig(), smtp)
	if _, err := s.Put(t.Context(), Settings{SenderAddress: "news@saved.example"}); err != nil {
		t.Fatal(err)
	}
	server.refuse["news@saved.example"] = "550 5.7.1 not yours"
	if err := s.Send(t.Context(), email.Message{To: "ana@example.com", Key: "invite", Subject: "Hi", Text: "Hi"}); err != nil {
		t.Fatal(err)
	}
	if len(server.took) != 1 {
		t.Fatalf("the server took %d mails, want 1", len(server.took))
	}
	_, id, _ := strings.Cut(server.took[0], "Message-ID: <")
	id, _, _ = strings.Cut(id, ">")
	var kept []string
	if err := pool.QueryRow(t.Context(), `SELECT ARRAY(SELECT message_id FROM sent_mails)`).Scan(&kept); err != nil || !slices.Equal(kept, []string{id}) {
		t.Fatalf("kept ids %v, %v, want only the one of the mail that went out, %q", kept, err, id)
	}
	if err := fromMailgun(t, s, "evt_1", "ana@example.com", id); err != nil || len(stored(t, pool)) != 2 {
		t.Errorf("its report = %v, stored %q", err, stored(t, pool))
	}
}

func TestAReturnedTestIsListedAsATest(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, reportConfig(), mailer)
	if result, err := s.SendTest(t.Context(), "invite", "admin@example.com"); err != nil || !result.Sent {
		t.Fatalf("test = %+v, %v", result, err)
	}
	if err := fromMailgun(t, s, "evt_1", "admin@example.com", mailer.sent[0].MessageID); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Failures(t.Context(), 50, 0); err != nil || len(list) != 1 || list[0].Kind != "test" || list[0].Name != "Test" {
		t.Errorf("not delivered = %+v, %v, want the test", list, err)
	}
}

func TestReturnedMailIsListedForAWeekBetweenTheRefusedOnes(t *testing.T) {
	pool := testdb.Open(t)
	mailer := &recordingMailer{}
	s := NewStore(pool, reportConfig(), mailer)
	add := func(key, id string, age time.Duration) {
		t.Helper()
		if err := s.Send(t.Context(), email.Message{To: id + "@example.com", Key: key}); err != nil {
			t.Fatal(err)
		}
		if err := fromMailgun(t, s, id, id+"@example.com", mailer.sent[len(mailer.sent)-1].MessageID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE mail_reports SET received_at = now() - make_interval(secs => $2) WHERE id = 'mailgun:' || $1`, id, age.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	add("invite", "new", time.Hour)
	add("", "middle", 3*time.Hour)
	add("invite", "old", 8*24*time.Hour)
	if _, err := pool.Exec(t.Context(), `INSERT INTO river_job (kind, state, args, max_attempts, finalized_at, errors)
		VALUES ($1, 'discarded', '{}', 1, now() - interval '2 hours', ARRAY['{"error":"smtp rcpt: 550 no"}'::jsonb])`, auth.PasswordResetMailArgs{}.Kind()); err != nil {
		t.Fatal(err)
	}
	names := func(limit, offset int) (list []string) {
		t.Helper()
		failures, err := s.Failures(t.Context(), limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range failures {
			list = append(list, f.Name)
		}
		return list
	}
	if got, want := names(50, 0), []string{"Invitation", "Password reset", "Notification"}; !slices.Equal(got, want) {
		t.Errorf("not delivered = %v, want %v", got, want)
	}
	if got, want := names(1, 1), []string{"Password reset"}; !slices.Equal(got, want) {
		t.Errorf("the second page = %v, want %v", got, want)
	}
}

func TestSettingsNameTheWebhooksButNotTheirSecrets(t *testing.T) {
	cfg := testConfig
	cfg.AdminURL += "/"
	cfg.WebhookSecrets = map[string]logging.Secret{"resend": resendSecret}
	o, err := NewStore(testdb.Open(t), cfg, nil).Get(t.Context())
	want := []Webhook{
		{"resend", "Resend", "https://admin.example.test/api/v1/admin/integrations/email/webhooks/resend", true},
		{"mailgun", "Mailgun", "https://admin.example.test/api/v1/admin/integrations/email/webhooks/mailgun", false},
	}
	if err != nil || !slices.Equal(o.Webhooks, want) {
		t.Errorf("webhooks = %+v, %v, want %+v", o.Webhooks, err, want)
	}
}
