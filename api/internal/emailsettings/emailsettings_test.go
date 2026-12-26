package emailsettings

import (
	"context"
	"errors"
	"fmt"
	"net"
	netmail "net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
	"gocms/api/internal/notifications"
	"gocms/api/internal/testdb"
)

type recordingMailer struct {
	sent []email.Message
	err  error
}

func (m *recordingMailer) Send(_ context.Context, msg email.Message) error {
	m.sent = append(m.sent, msg)
	return m.err
}

var testConfig = Config{Driver: "smtp", From: "Sill <noreply@env.example>", AdminURL: "https://admin.example.test"}

func TestPutRefusesHeaderInjectionAndBadAddresses(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	for _, tc := range []struct {
		field string
		in    Settings
	}{
		{"sender_name", Settings{SenderName: "News\r\nBcc: eve@example.com"}},
		{"sender_name", Settings{SenderName: "News\n"}},
		{"sender_name", Settings{SenderName: strings.Repeat("é", 101)}},
		{"sender_address", Settings{SenderAddress: "news@example.com\r\nBcc: eve@example.com"}},
		{"sender_address", Settings{SenderAddress: "news@example.com\n"}},
		{"sender_address", Settings{SenderAddress: "News <news@example.com>"}},
		{"sender_address", Settings{SenderAddress: "news@localhost"}},
		{"sender_address", Settings{SenderAddress: "news@[127.0.0.1]"}},
		{"sender_address", Settings{SenderAddress: "news@exämple.com"}},
		{"reply_to", Settings{ReplyTo: "a@example.com, b@example.com"}},
		{"reply_to", Settings{ReplyTo: "a@example.com\nBcc: b@example.com"}},
		{"dkim_selector", Settings{DKIMSelector: "s1._domainkey.example.com."}},
		{"dkim_selector", Settings{DKIMSelector: "s1 s2"}},
	} {
		_, err := s.Put(t.Context(), tc.in, nil)
		var ve ValidationError
		if !errors.As(err, &ve) || ve.Field != tc.field {
			t.Errorf("Put(%+v) = %v, want a ValidationError on %s", tc.in, err, tc.field)
		}
	}
	if o, err := s.Get(t.Context()); err != nil || o.Settings != (Settings{UpdatedAt: o.UpdatedAt}) {
		t.Errorf("a refused save left %+v, %v", o.Settings, err)
	}
}

// SMTP allows 998 bytes on a line, and an encoded name is several times as long
// as the name.
func TestPutRefusesASenderNameTooLongForAMailHeader(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	for _, name := range []string{strings.Repeat("信", 100), strings.Repeat("📬", 100)} {
		_, err := s.Put(t.Context(), Settings{SenderName: name}, nil)
		var ve ValidationError
		if !errors.As(err, &ve) || ve.Field != "sender_name" || !strings.Contains(ve.Msg, "too long once encoded") {
			t.Errorf("Put(100 x %q) = %v, want a ValidationError on sender_name", []rune(name)[0], err)
		}
	}
	for _, name := range []string{strings.Repeat("é", 100), strings.Repeat("信", 50)} {
		if _, err := s.Put(t.Context(), Settings{SenderName: name}, nil); err != nil {
			t.Errorf("Put(%d x %q) = %v, want it saved", len([]rune(name)), []rune(name)[0], err)
		}
	}
}

func TestPutRefusesAnAddressTooLongBesideTheConfiguredName(t *testing.T) {
	cfg := testConfig
	cfg.From = (&netmail.Address{Name: strings.Repeat("信", 75), Address: "noreply@env.example"}).String()
	s := NewStore(testdb.Open(t), cfg, nil)
	long := Settings{SenderAddress: "news@" + strings.Repeat(strings.Repeat("a", 60)+".", 3) + "example"}
	var ve ValidationError
	if _, err := s.Put(t.Context(), long, nil); !errors.As(err, &ve) || ve.Field != "sender_address" {
		t.Errorf("Put(long address) = %v, want a ValidationError on sender_address", err)
	}
	long.SenderName = "News"
	for _, in := range []Settings{long, {SenderAddress: "news@example.com"}, {}} {
		if _, err := s.Put(t.Context(), in, nil); err != nil {
			t.Errorf("Put(%+v) = %v, want it saved", in, err)
		}
	}
}

func TestPutRefusesASaveFromAnOlderRead(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	s.LookupTXT = (&zone{}).lookup
	first, err := s.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Neither a switch nor a domain check makes an open sender form stale, also
	// when it creates the row.
	if _, err := s.PutEvents(t.Context(), map[string]bool{notifications.EventTokenExpiring: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckDomain(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Put(t.Context(), Settings{SenderName: "News", UpdatedAt: first.UpdatedAt}, nil)
	if err != nil || saved.SenderName != "News" {
		t.Fatalf("first save = %+v, %v", saved.Settings, err)
	}
	if _, err := s.Put(t.Context(), Settings{ReplyTo: "desk@example.com", UpdatedAt: first.UpdatedAt}, nil); !errors.Is(err, ErrStale) || !errors.Is(err, db.ErrConflict) {
		t.Errorf("a save from the older read = %v, want ErrStale", err)
	}
	if o, err := s.Get(t.Context()); err != nil || o.SenderName != "News" || o.ReplyTo != "" {
		t.Errorf("after the refused save: %+v, %v, want the newer save kept", o.Settings, err)
	}
	if o, err := s.Put(t.Context(), Settings{SenderName: "News", ReplyTo: "desk@example.com", UpdatedAt: saved.UpdatedAt}, nil); err != nil || o.ReplyTo != "desk@example.com" {
		t.Errorf("a save from the latest read = %+v, %v", o.Settings, err)
	}
	if _, err := s.Put(t.Context(), Settings{SenderName: "Desk"}, nil); err != nil {
		t.Errorf("a save that names no read = %v, want it saved", err)
	}
	if list, err := s.Mails(t.Context()); err != nil || !slices.ContainsFunc(list, func(m Mail) bool { return m.Key == notifications.EventTokenExpiring && !m.Enabled }) {
		t.Errorf("the sender saves turned a switch back on: %+v, %v", list, err)
	}
}

func TestOnlyOneOfTwoSavesFromTheSameReadPasses(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	for _, round := range []string{"first save ever", "later save"} {
		read, err := s.Get(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 8)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				_, errs[i] = s.Put(t.Context(), Settings{SenderName: fmt.Sprintf("%s %d", round, i), UpdatedAt: read.UpdatedAt}, nil)
			})
		}
		wg.Wait()
		passed := 0
		for _, err := range errs {
			if err == nil {
				passed++
			} else if !errors.Is(err, ErrStale) {
				t.Errorf("%s: %v, want ErrStale", round, err)
			}
		}
		if passed != 1 {
			t.Errorf("%s: %d of %d saves passed, want 1", round, passed, len(errs))
		}
	}
}

func TestSendUsesTheSavedSenderAndFallsBackToTheEnvironment(t *testing.T) {
	mailer := &recordingMailer{}
	s := NewStore(testdb.Open(t), testConfig, mailer)
	send := func() email.Message {
		t.Helper()
		if err := s.Send(t.Context(), email.Message{To: "ana@example.com", Subject: "Hi"}); err != nil {
			t.Fatal(err)
		}
		return mailer.sent[len(mailer.sent)-1]
	}
	if m := send(); m.From != `"Sill" <noreply@env.example>` || m.ReplyTo != "" {
		t.Errorf("without settings: from %q, reply to %q", m.From, m.ReplyTo)
	}
	if _, err := s.Put(t.Context(), Settings{SenderAddress: "news@example.com", ReplyTo: "help@example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	if m := send(); m.From != `"Sill" <news@example.com>` || m.ReplyTo != "help@example.com" {
		t.Errorf("with an address: from %q, reply to %q", m.From, m.ReplyTo)
	}
	if _, err := s.Put(t.Context(), Settings{SenderName: "News"}, nil); err != nil {
		t.Fatal(err)
	}
	if m := send(); m.From != `"News" <noreply@env.example>` {
		t.Errorf("with a name: from %q", m.From)
	}
	off := NewStore(s.pool, Config{}, nil)
	if err := off.Send(t.Context(), email.Message{To: "ana@example.com"}); !errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
		t.Errorf("Send without a driver = %v, want ErrEmailDeliveryUnavailable", err)
	}
}

func TestPutEvents(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	enabled := func(list []Mail) []string {
		var on []string
		for _, m := range list {
			if m.Enabled {
				on = append(on, m.Key)
			}
		}
		return on
	}
	all, err := s.Mails(t.Context())
	if err != nil || len(enabled(all)) != len(all) {
		t.Fatalf("before a save %v are on, %v, want all", enabled(all), err)
	}
	for _, m := range all {
		if m.Always == slices.Contains(notifications.SiteEvents, m.Key) {
			t.Errorf("%s: always = %v", m.Key, m.Always)
		}
	}
	for _, bad := range []map[string]bool{{"password_reset": false}, {notifications.EventSignInAlert: false}, {mailtexts.SignedInAfterFailures.Key: false}, {"entry.published": false}} {
		var ve ValidationError
		if _, err := s.PutEvents(t.Context(), bad); !errors.As(err, &ve) || ve.Field != "events" {
			t.Errorf("PutEvents(%v) = %v, want a ValidationError", bad, err)
		}
	}
	if _, err := s.PutEvents(t.Context(), map[string]bool{notifications.EventTokenExpiring: false}); err != nil {
		t.Fatal(err)
	}
	// A sender save and an events save share the row and must not undo each other.
	if _, err := s.Put(t.Context(), Settings{SenderName: "News"}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := s.Mails(t.Context())
	if err != nil || len(enabled(after)) != len(all)-1 || slices.Contains(enabled(after), notifications.EventTokenExpiring) {
		t.Errorf("after the save %v are on, %v", enabled(after), err)
	}
	// Nor must two saves that name different switches, as from two open pages.
	if _, err := s.PutEvents(t.Context(), map[string]bool{notifications.EventInviteRenewal: false}); err != nil {
		t.Fatal(err)
	}
	last, err := s.PutEvents(t.Context(), map[string]bool{notifications.EventTokenExpiring: true})
	if err != nil || !slices.Contains(enabled(last), notifications.EventTokenExpiring) || slices.Contains(enabled(last), notifications.EventInviteRenewal) {
		t.Errorf("after saves of one switch each %v are on, %v; want all but the invite", enabled(last), err)
	}
	if after, err := s.Mails(t.Context()); err != nil || !slices.Equal(enabled(after), enabled(last)) {
		t.Errorf("the save answered %v, %v are on, %v", enabled(last), enabled(after), err)
	}
}

// Every mail a worker sends has a preview, and the preview is the worker's own
// wording: the notification below goes through the queue and must match.
func TestPreviewsAreTheMailsThatAreSent(t *testing.T) {
	pool := testdb.Open(t)
	s := NewStore(pool, testConfig, nil)
	previews, err := s.Previews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mails, err := s.Mails(t.Context())
	if err != nil || len(previews) != len(mails) {
		t.Fatalf("%d previews for %d mails, %v", len(previews), len(mails), err)
	}
	byKey := map[string]Preview{}
	for _, p := range previews {
		if p.Subject == "" || p.Text == "" || p.Lang != "en" {
			t.Errorf("%s: incomplete preview %+v", p.Key, p)
		}
		byKey[p.Key] = p
	}
	if got := byKey[mailtexts.PasswordReset.Key].Text; !strings.Contains(got, "https://admin.example.test/reset-password#token=example") {
		t.Errorf("password reset preview lacks the link:\n%s", got)
	}

	user, err := auth.NewStore(pool).CreateUser(t.Context(), uuid.NewString()+"@example.test", "Inviter", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	store := notifications.NewStore(pool, testConfig.AdminURL)
	store.SetEmailJobs(testdb.Jobs(t, pool))
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, err := store.Notify(t.Context(), tx, user.ID, notifications.InviteRenewal("sam@example.com"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var subject, body string
	if err := pool.QueryRow(t.Context(), `SELECT subject, body FROM email_outbox`).Scan(&subject, &body); err != nil {
		t.Fatal(err)
	}
	if p := byKey[notifications.EventInviteRenewal]; p.Subject != subject || p.Text != body {
		t.Errorf("preview %+v differs from the queued mail %q %q", p, subject, body)
	}
}

func TestSendTest(t *testing.T) {
	mailer := &recordingMailer{}
	s := NewStore(testdb.Open(t), testConfig, mailer)
	r, err := s.SendTest(t.Context(), "invite", "me@example.com")
	if err != nil || !r.Sent || r.To != "me@example.com" {
		t.Fatalf("SendTest = %+v, %v", r, err)
	}
	if m := mailer.sent[0]; m.To != "me@example.com" || m.Subject != "[Test] You are invited to join the admin" {
		t.Errorf("sent %+v", m)
	}
	mailer.err = errors.New("smtp mail from: 553 5.7.1 <noreply@env.example>: not yours")
	if r, err = s.SendTest(t.Context(), "invite", "me@example.com"); err != nil || r.Sent || r.Reason != "The mail server refused the sender address (553)" {
		t.Errorf("refused test = %+v, %v", r, err)
	}
	var ve ValidationError
	if _, err := s.SendTest(t.Context(), "nope", "me@example.com"); !errors.As(err, &ve) || ve.Field != "key" {
		t.Errorf("unknown key = %v, want a ValidationError", err)
	}
}

func TestFailuresNameTheMailButNotItsOwner(t *testing.T) {
	pool := testdb.Open(t)
	s := NewStore(pool, testConfig, nil)
	add := func(kind, state, args, errText string, age time.Duration) {
		t.Helper()
		at := time.Now().Add(-age).UTC()
		var finalized *time.Time
		if state != "retryable" {
			finalized = &at
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO river_job (kind, state, args, max_attempts, queue, finalized_at, errors)
			VALUES ($1, $2::river_job_state, $3::jsonb, 10, 'default', $4, ARRAY[
				jsonb_build_object('at', $5::text, 'attempt', 1, 'error', 'smtp dial: first', 'trace', ''),
				jsonb_build_object('at', $5::text, 'attempt', 2, 'error', $6::text, 'trace', '')])`,
			kind, state, args, finalized, at.Format(time.RFC3339Nano), errText); err != nil {
			t.Fatalf("add %s job: %v", kind, err)
		}
	}
	refused := "smtp rcpt: 550 5.1.1 <ana@example.com>: unknown"
	add("password_reset_mail", "discarded", `{"user_id":"00000000-0000-0000-0000-000000000000","email":"ana@example.com"}`, refused, 4*time.Hour)
	add("email_change_mail", "discarded", `{"notice_to":"ana@example.com","new_email":"eve@example.com"}`, refused, 3*time.Hour)
	add("notification_mail", "retryable", `{"outbox_id":"00000000-0000-0000-0000-000000000000"}`, "smtp auth: 535 no", 2*time.Hour)
	add("drafts_digest_mail", "discarded", `{"user_id":"00000000-0000-0000-0000-000000000000","day":"2026-12-10"}`, "smtp dial: no route", 5*time.Hour)
	add("webhook_delivery", "discarded", `{}`, "smtp dial: other", time.Hour)
	add("invite_mail", "completed", `{}`, "smtp dial: other", time.Hour)

	list, err := s.Failures(t.Context(), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		kind, name, reason string
		retrying           bool
	}
	var got []row
	for _, f := range list {
		got = append(got, row{f.Kind, f.Name, f.Reason, f.Retrying})
	}
	want := []row{
		{"notification", "Notification", "The mail server refused the sign-in (535)", true},
		{"email_change_notice", "Address about to change", "The mail server refused the recipient (550)", false},
		{"password_reset", "Password reset", "The mail server refused the recipient (550)", false},
		{"drafts.digest", "Drafts left by agents", "Could not connect to the mail server", false},
	}
	if !slices.Equal(got, want) {
		t.Errorf("failures = %+v, want %+v", got, want)
	}
	if age := time.Since(list[0].FailedAt); age < 119*time.Minute || age > 121*time.Minute {
		t.Errorf("failed_at is %s ago, want the last attempt's time", age)
	}
}

// zone is a DNS server in a map. A name it lacks does not exist.
type zone struct {
	records map[string][]string
	errs    map[string]error
	mu      sync.Mutex
	asked   []string
}

func (z *zone) lookup(ctx context.Context, name string) ([]string, error) {
	z.mu.Lock()
	z.asked = append(z.asked, name)
	z.mu.Unlock()
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("lookup without a time limit")
	}
	if err := z.errs[name]; err != nil {
		return nil, err
	}
	if r, ok := z.records[name]; ok {
		return r, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func TestCheckDomain(t *testing.T) {
	const goodKey = "v=DKIM1; k=rsa; p=TUlHZk1BMEdDU3FHU0li"
	for _, tc := range []struct {
		name    string
		address string
		records map[string][]string
		// spf, dkim, dmarc are the wanted statuses; value is the wanted Value of
		// the first record that is not found.
		spf, dkim, dmarc, value string
	}{
		{"all found", "a@example.com", map[string][]string{
			"example.com.":               {"google-site-verification=x", "v=spf1 include:mail.example ~all"},
			"s1._domainkey.example.com.": {goodKey},
			"_dmarc.example.com.":        {"v=DMARC1; p=quarantine; rua=mailto:d@example.com"},
		}, "found", "found", "found", ""},
		{"nothing there", "a@example.com", nil, "missing", "missing", "missing", spfExample},
		{"two SPF records", "a@example.com", map[string][]string{
			"example.com.": {"v=spf1 include:a.example -all", "v=spf1 ip4:192.0.2.1 include:A.example redirect=b.example"},
		}, "wrong", "missing", "missing", "v=spf1 include:a.example ip4:192.0.2.1 include:b.example ~all"},
		{"SPF for everyone", "a@example.com", map[string][]string{"example.com.": {"v=spf1 a +all"}}, "wrong", "missing", "missing", "v=spf1 a ~all"},
		{"SPF for nobody", "a@example.com", map[string][]string{"example.com.": {"v=spf1 -all"}}, "wrong", "missing", "missing", spfExample},
		{"SPF by redirect", "a@example.com", map[string][]string{"example.com.": {"v=spf1 redirect=_spf.example.com"}}, "found", "missing", "missing", dkimExample},
		{"SPF with a semicolon", "a@example.com", map[string][]string{"example.com.": {"v=spf1; a -all"}}, "wrong", "missing", "missing", spfExample},
		{"revoked key", "a@example.com", map[string][]string{
			"example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.example.com.": {"v=DKIM1; p="},
		}, "found", "wrong", "missing", dkimExample},
		{"damaged key", "a@example.com", map[string][]string{
			"example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.example.com.": {"v=DKIM1; k=rsa; p=TUlHZk1BMEdDU3FHU0l"},
		}, "found", "wrong", "missing", dkimExample},
		{"DMARC without a policy", "a@example.com", map[string][]string{
			"example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.example.com.": {goodKey},
			"_dmarc.example.com.":        {"v=DMARC1; rua=mailto:d@example.com"},
		}, "found", "found", "wrong", dmarcExample},
		{"two DMARC records", "a@example.com", map[string][]string{
			"example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.example.com.": {goodKey},
			"_dmarc.example.com.":        {"v=DMARC1", "v=DMARC1; p=reject"},
		}, "found", "found", "wrong", "v=DMARC1; p=reject"},
		// Cut to what fits on the screen, the one to keep would be a broken record.
		{"two DMARC records, a long one", "a@example.com", map[string][]string{
			"example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.example.com.": {goodKey},
			"_dmarc.example.com.":        {"v=DMARC1", "v=DMARC1; p=reject; rua=mailto:" + strings.Repeat("d", 500) + "@example.com"},
		}, "found", "found", "wrong", ""},
		{"DMARC on the parent", "a@news.shop.example.com", map[string][]string{
			"news.shop.example.com.":               {"v=spf1 a -all"},
			"s1._domainkey.news.shop.example.com.": {goodKey},
			"_dmarc.example.com.":                  {"v=DMARC1; p=reject"},
		}, "found", "found", "found", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore(testdb.Open(t), testConfig, nil)
			z := &zone{records: tc.records}
			s.LookupTXT = z.lookup
			if _, err := s.Put(t.Context(), Settings{SenderAddress: tc.address, DKIMSelector: "s1"}, nil); err != nil {
				t.Fatal(err)
			}
			check, err := s.CheckDomain(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			got := []string{check.Records[0].Status, check.Records[1].Status, check.Records[2].Status}
			if want := []string{tc.spf, tc.dkim, tc.dmarc}; !slices.Equal(got, want) {
				t.Errorf("statuses = %v, want %v: %+v", got, want, check.Records)
			}
			value := ""
			for _, r := range check.Records {
				if r.Value != "" {
					value = r.Value
					break
				}
			}
			if value != tc.value {
				t.Errorf("value = %q, want %q", value, tc.value)
			}
			for _, name := range z.asked {
				if !strings.HasSuffix(name, "example.com.") {
					t.Errorf("asked DNS for %q", name)
				}
			}
		})
	}
}

func TestDomainCheckIsKeptForTheDomainItLookedAt(t *testing.T) {
	s := NewStore(testdb.Open(t), testConfig, nil)
	hostile := "v=spf1 \x00\u202e" + strings.Repeat("x", 5000)
	z := &zone{
		records: map[string][]string{"env.example.": {hostile}},
		errs:    map[string]error{"_dmarc.env.example.": &net.DNSError{Err: "i/o timeout", Server: "10.0.0.2:53", IsTimeout: true}},
	}
	s.LookupTXT = z.lookup
	if o, err := s.Get(t.Context()); err != nil || o.DomainCheck != nil {
		t.Fatalf("before a check: %+v, %v", o.DomainCheck, err)
	}
	if _, err := s.CheckDomain(t.Context()); err != nil {
		t.Fatal(err)
	}
	o, err := s.Get(t.Context())
	if err != nil || o.DomainCheck == nil || o.DomainCheck.Domain != "env.example" || time.Since(o.DomainCheck.CheckedAt) > time.Minute {
		t.Fatalf("stored check = %+v, %v", o.DomainCheck, err)
	}
	spf, dkim, dmarc := o.DomainCheck.Records[0], o.DomainCheck.Records[1], o.DomainCheck.Records[2]
	if n := len([]rune(spf.Found[0])); n != maxShownRunes+1 || strings.ContainsAny(spf.Found[0], "\x00\u202e") {
		t.Errorf("shown answer has %d characters: %q", n, spf.Found[0][:40])
	}
	if dkim.Status != StatusUnknown || dkim.Name != "" {
		t.Errorf("DKIM without a selector = %+v", dkim)
	}
	if dmarc.Status != StatusUnknown || strings.Contains(dmarc.Message, "10.0.0.2") {
		t.Errorf("DMARC after a timeout = %+v", dmarc)
	}

	if o, err = s.Put(t.Context(), Settings{SenderAddress: "news@example.com"}, nil); err != nil || o.DomainCheck != nil {
		t.Errorf("another domain still shows the old check: %+v, %v", o.DomainCheck, err)
	}
	if o, err = s.Put(t.Context(), Settings{SenderAddress: "other@ENV.example"}, nil); err != nil || o.DomainCheck == nil {
		t.Errorf("the checked domain lost its check: %+v, %v", o.DomainCheck, err)
	}

	none := NewStore(s.pool, Config{}, nil)
	if _, err := none.Put(t.Context(), Settings{}, nil); err != nil {
		t.Fatal(err)
	}
	var ve ValidationError
	if _, err := none.CheckDomain(t.Context()); !errors.As(err, &ve) {
		t.Errorf("check without a sender = %v, want a ValidationError", err)
	}
}
