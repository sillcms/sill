package notifications

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
	"gocms/api/internal/testdb"
)

func TestQuietUntil(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 10, h, m, 0, 0, london) }
	tomorrow := func(h, m int) time.Time { return time.Date(2026, 12, 11, h, m, 0, 0, london) }
	cases := []struct {
		name       string
		now        time.Time
		start, end int
		quiet      bool
		until      time.Time
	}{
		{"overnight, late evening", at(23, 0), 22 * 60, 7 * 60, true, tomorrow(7, 0)},
		{"overnight, early morning", at(6, 59), 22 * 60, 7 * 60, true, at(7, 0)},
		{"overnight, at the end", at(7, 0), 22 * 60, 7 * 60, false, time.Time{}},
		{"overnight, daytime", at(12, 0), 22 * 60, 7 * 60, false, time.Time{}},
		{"daytime window, inside", at(13, 15), 12 * 60, 14 * 60, true, at(14, 0)},
		{"daytime window, at the start", at(12, 0), 12 * 60, 14 * 60, true, at(14, 0)},
		{"daytime window, before", at(11, 59), 12 * 60, 14 * 60, false, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			until, quiet := quietUntil(tc.now, tc.start, tc.end)
			if quiet != tc.quiet || !until.Equal(tc.until) {
				t.Fatalf("quietUntil = %s %v, want %s %v", until, quiet, tc.until, tc.quiet)
			}
		})
	}
}

func TestDecodePreferences(t *testing.T) {
	p, err := DecodePreferences(strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("empty body: %v", err)
	}
	if !p.EmailEnabled || !p.Events[EventTokenExpiring] || p.QuietHours != nil {
		t.Fatalf("defaults = %+v", p)
	}
	p, err = DecodePreferences(strings.NewReader(`{"email_enabled":false,"events":{"token.expiring":false},"quiet_hours":{"start":"22:00","end":"07:30"}}`))
	if err != nil {
		t.Fatalf("full body: %v", err)
	}
	if p.EmailEnabled || p.Events[EventTokenExpiring] || p.QuietHours == nil || p.QuietHours.TimeZone != "UTC" {
		t.Fatalf("decoded = %+v %+v", p, p.QuietHours)
	}
	for _, body := range []string{
		`{"events":{"entry.published":true}}`,
		`{"quiet_hours":{"start":"24:00","end":"07:00"}}`,
		`{"quiet_hours":{"start":"07:00","end":"07:00"}}`,
		`{"quiet_hours":{"start":"22:00","end":"07:00","time_zone":"Mars/Olympus"}}`,
		`{"quiet_hours":{"start":"22:00","end":"07:00","time_zone":"Local"}}`,
		`{"sms":true}`,
		`[]`,
	} {
		_, err := DecodePreferences(strings.NewReader(body))
		var ve ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("DecodePreferences(%s) = %v, want a ValidationError", body, err)
		}
	}
}

type recordingJobs struct{ args []river.JobArgs }

func (r *recordingJobs) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{}, nil
}

type recordingMailer struct {
	sent []email.Message
	err  error
}

func (m *recordingMailer) Send(_ context.Context, msg email.Message) error {
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

func newUser(t *testing.T, pool *pgxpool.Pool) auth.User {
	t.Helper()
	u, err := auth.NewStore(pool).CreateUser(t.Context(), uuid.NewString()+"@example.test", "Notified", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

func notify(t *testing.T, s *Store, userID uuid.UUID, n New) bool {
	t.Helper()
	var created bool
	err := pgx.BeginFunc(t.Context(), s.pool, func(tx pgx.Tx) error {
		var err error
		created, err = s.Notify(t.Context(), tx, userID, n)
		return err
	})
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	return created
}

func outboxIDs(jobs *recordingJobs) []uuid.UUID {
	var ids []uuid.UUID
	for _, a := range jobs.args {
		if m, ok := a.(MailArgs); ok {
			ids = append(ids, m.OutboxID)
		}
	}
	return ids
}

func TestNotifyQueuesEmailByPreference(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test/")
	s.SetEmailJobs(jobs)
	u := newUser(t, pool)

	n := New{Event: EventTokenExpiring, Title: "Token expiring", Body: "Soon.", Link: "/tokens", DedupeKey: "k1"}
	if !notify(t, s, u.ID, n) {
		t.Fatal("first notify created nothing")
	}
	if notify(t, s, u.ID, n) {
		t.Fatal("second notify with the same dedupe key created another notification")
	}
	ids := outboxIDs(jobs)
	if len(ids) != 1 {
		t.Fatalf("queued %d emails, want 1", len(ids))
	}
	var to, subject, body string
	if err := pool.QueryRow(ctx, `SELECT to_address, subject, body FROM email_outbox WHERE id = $1`, ids[0]).Scan(&to, &subject, &body); err != nil {
		t.Fatalf("load outbox: %v", err)
	}
	if to != u.Email || subject != "Token expiring" || body != "Soon.\n\nhttps://admin.example.test/tokens" {
		t.Fatalf("outbox = %q %q %q", to, subject, body)
	}

	off := defaultPreferences()
	off.Events[EventTokenExpiring] = false
	if _, err := s.PutPreferences(ctx, u.ID, off); err != nil {
		t.Fatalf("put preferences: %v", err)
	}
	notify(t, s, u.ID, New{Event: EventTokenExpiring, Title: "Another"})
	if got := len(outboxIDs(jobs)); got != 1 {
		t.Fatalf("event turned off: queued %d emails, want still 1", got)
	}
	page, err := s.List(ctx, u.ID, false, 50, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Items) != 2 || page.UnreadCount != 2 {
		t.Fatalf("in-app notifications = %d unread %d, want 2 and 2", len(page.Items), page.UnreadCount)
	}
}

func TestNotifyWithoutEmailKeepsInAppOnly(t *testing.T) {
	pool := testdb.Open(t)
	s := NewStore(pool, "https://admin.example.test")
	u := newUser(t, pool)
	notify(t, s, u.ID, New{Event: EventTokenExpiring, Title: "Hi"})
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM email_outbox`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("outbox has %d rows with email off, want 0", n)
	}
}

func mailJob(id uuid.UUID, attempt int) *river.Job[MailArgs] {
	return &river.Job[MailArgs]{JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 10}, Args: MailArgs{OutboxID: id}}
}

func TestMailWorker(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	u := newUser(t, pool)
	status := func(id uuid.UUID) string {
		t.Helper()
		var st string
		if err := pool.QueryRow(ctx, `SELECT status FROM email_outbox WHERE id = $1`, id).Scan(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	queue := func() uuid.UUID {
		t.Helper()
		notify(t, s, u.ID, New{Event: EventTokenExpiring, Title: "Subject", Body: "Body"})
		ids := outboxIDs(jobs)
		return ids[len(ids)-1]
	}

	mailer := &recordingMailer{}
	w := NewMailWorker(pool, mailer)
	w.now = func() time.Time { return time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC) }

	id := queue()
	if err := w.Work(ctx, mailJob(id, 1)); err != nil {
		t.Fatalf("work: %v", err)
	}
	if len(mailer.sent) != 1 || mailer.sent[0].To != u.Email || status(id) != "sent" {
		t.Fatalf("sent %+v, status %q", mailer.sent, status(id))
	}
	if err := w.Work(ctx, mailJob(id, 2)); err != nil || len(mailer.sent) != 1 {
		t.Fatalf("rerun of a sent email: err %v, sent %d times", err, len(mailer.sent))
	}

	quiet := defaultPreferences()
	quiet.QuietHours = &QuietHours{Start: "22:00", End: "07:00", TimeZone: "UTC"}
	if _, err := s.PutPreferences(ctx, u.ID, quiet); err != nil {
		t.Fatal(err)
	}
	id = queue()
	err := w.Work(ctx, mailJob(id, 1))
	var snooze *rivertype.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration != 8*time.Hour {
		t.Fatalf("work in quiet hours = %v, want a snooze of 8h", err)
	}
	if len(mailer.sent) != 1 || status(id) != "queued" {
		t.Fatalf("quiet hours sent mail: %d sent, status %q", len(mailer.sent), status(id))
	}

	quiet.EmailEnabled = false
	if _, err := s.PutPreferences(ctx, u.ID, quiet); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mailJob(id, 1)); err != nil {
		t.Fatalf("work after email turned off: %v", err)
	}
	if len(mailer.sent) != 1 || status(id) != "cancelled" {
		t.Fatalf("email off: %d sent, status %q", len(mailer.sent), status(id))
	}

	if _, err := s.PutPreferences(ctx, u.ID, defaultPreferences()); err != nil {
		t.Fatal(err)
	}
	mailer.err = errors.New("smtp down")
	id = queue()
	if err := w.Work(ctx, mailJob(id, 1)); err == nil {
		t.Fatal("work with a failing mailer returned nil")
	}
	if status(id) != "queued" {
		t.Fatalf("status after a retryable failure = %q, want queued", status(id))
	}
	if err := w.Work(ctx, mailJob(id, 10)); err == nil {
		t.Fatal("last attempt with a failing mailer returned nil")
	}
	if status(id) != "failed" {
		t.Fatalf("status after the last attempt = %q, want failed", status(id))
	}
}

func TestTokenExpiryWorker(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	s := NewStore(pool, "https://admin.example.test")
	authStore := auth.NewStore(pool)
	owner := newUser(t, pool)
	soon := time.Now().Add(3 * 24 * time.Hour)
	later := time.Now().Add(30 * 24 * time.Hour)
	for name, exp := range map[string]*time.Time{"deploy bot": &soon, "later": &later, "forever": nil} {
		if _, _, err := authStore.CreateToken(ctx, owner.ID, name, exp); err != nil {
			t.Fatalf("create token: %v", err)
		}
	}
	gone := newUser(t, pool)
	if _, _, err := authStore.CreateToken(ctx, gone.ID, "old", &soon); err != nil {
		t.Fatal(err)
	}
	if _, err := authStore.DeactivateUser(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}

	w := NewTokenExpiryWorker(s)
	for range 2 {
		if err := w.Work(ctx, &river.Job[TokenExpiryArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
			t.Fatalf("work: %v", err)
		}
	}
	page, err := s.List(ctx, owner.ID, false, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || !strings.Contains(page.Items[0].Title, `"deploy bot"`) || page.Items[0].Link != "/tokens" {
		t.Fatalf("owner notifications = %+v, want one for the deploy bot token", page.Items)
	}
	if n, err := s.UnreadCount(ctx, gone.ID); err != nil || n != 0 {
		t.Fatalf("deactivated user unread = %d %v, want 0", n, err)
	}
}

func TestTokenExpiryWorkerEmailsOwnerOncePerToken(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	owner := newUser(t, pool)
	firstExpiry := time.Now().Add(3*24*time.Hour + time.Hour).UTC().Truncate(time.Minute)
	secondExpiry := firstExpiry.Add(time.Hour)
	for _, expiresAt := range []time.Time{firstExpiry, secondExpiry} {
		if _, _, err := auth.NewStore(pool).CreateToken(ctx, owner.ID, "deploy bot", &expiresAt); err != nil {
			t.Fatalf("create token: %v", err)
		}
	}

	w := NewTokenExpiryWorker(s)
	for range 2 {
		if err := w.Work(ctx, &river.Job[TokenExpiryArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
			t.Fatalf("work: %v", err)
		}
	}
	assertTokenEmails(t, pool, outboxIDs(jobs), owner.Email, "deploy bot", firstExpiry, secondExpiry)
}

func TestTokenExpiryWorkerEmailsAfterMailerIsConfigured(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	owner := newUser(t, pool)
	firstExpiry := time.Now().Add(3*24*time.Hour + time.Hour).UTC().Truncate(time.Minute)
	secondExpiry := firstExpiry.Add(time.Hour)
	for _, expiresAt := range []time.Time{firstExpiry, secondExpiry} {
		if _, _, err := auth.NewStore(pool).CreateToken(ctx, owner.ID, "deploy bot", &expiresAt); err != nil {
			t.Fatalf("create token: %v", err)
		}
	}
	job := &river.Job[TokenExpiryArgs]{JobRow: &rivertype.JobRow{}}

	// First sweep with no mailer: in-app reminders only.
	if err := NewTokenExpiryWorker(NewStore(pool, "https://admin.example.test")).Work(ctx, job); err != nil {
		t.Fatalf("work without email: %v", err)
	}
	if n, err := NewStore(pool, "").UnreadCount(ctx, owner.ID); err != nil || n != 2 {
		t.Fatalf("unread after first sweep = %d %v, want 2", n, err)
	}

	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	w := NewTokenExpiryWorker(s)
	for range 2 {
		if err := w.Work(ctx, job); err != nil {
			t.Fatalf("work with email: %v", err)
		}
	}
	assertTokenEmails(t, pool, outboxIDs(jobs), owner.Email, "deploy bot", firstExpiry, secondExpiry)
	if n, err := s.UnreadCount(ctx, owner.ID); err != nil || n != 2 {
		t.Fatalf("unread after email sweeps = %d %v, want still 2", n, err)
	}
}

type overlapJobs struct {
	mu           sync.Mutex
	args         []river.JobArgs
	firstEntered chan struct{}
	releaseFirst chan struct{}
	releaseOnce  sync.Once
}

func newOverlapJobs() *overlapJobs {
	return &overlapJobs{firstEntered: make(chan struct{}), releaseFirst: make(chan struct{})}
}

func (r *overlapJobs) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	r.args = append(r.args, args)
	first := len(r.args) == 1
	r.mu.Unlock()
	if first {
		close(r.firstEntered)
		<-r.releaseFirst
	}
	return &rivertype.JobInsertResult{}, nil
}

func (r *overlapJobs) release() {
	r.releaseOnce.Do(func() { close(r.releaseFirst) })
}

func (r *overlapJobs) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.args)
}

func TestNotifyOverlappingCatchUpQueuesOneEmail(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	owner := newUser(t, pool)
	n := New{
		Event:     EventTokenExpiring,
		Title:     "Token expiring",
		Body:      "Soon.",
		Link:      "/tokens",
		DedupeKey: "token-expiry:" + uuid.NewString(),
	}
	if !notify(t, NewStore(pool, "https://admin.example.test"), owner.ID, n) {
		t.Fatal("the first sweep created no notification")
	}

	jobs := newOverlapJobs()
	t.Cleanup(jobs.release)
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	run := func() error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			_, err := s.Notify(ctx, tx, owner.ID, n)
			return err
		})
	}
	firstDone := make(chan error, 1)
	go func() { firstDone <- run() }()
	select {
	case <-jobs.firstEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first catch-up did not reach its email job insert")
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- run() }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-secondDone:
			t.Fatalf("the second catch-up finished without overlapping: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the second catch-up never waited for the first")
		}
		time.Sleep(10 * time.Millisecond)
	}
	jobs.release()
	for name, done := range map[string]chan error{"first": firstDone, "second": secondDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s catch-up: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s catch-up did not finish", name)
		}
	}

	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM email_outbox WHERE user_id = $1`, owner.ID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 1 || jobs.count() != 1 {
		t.Fatalf("overlapping catch-up queued %d outbox rows and %d jobs, want 1 and 1", queued, jobs.count())
	}
}

// assertTokenEmails checks that ids are exactly one email to `to` per
// token expiry, each naming the token and linking to /tokens. Tokens may
// share their name, so their expiry times are what tell the reminders apart.
func assertTokenEmails(t *testing.T, pool *pgxpool.Pool, ids []uuid.UUID, to, tokenName string, expiries ...time.Time) {
	t.Helper()
	if len(ids) != len(expiries) {
		t.Fatalf("queued %d emails, want %d (one per token)", len(ids), len(expiries))
	}
	seen := map[string]int{}
	for _, id := range ids {
		var addr, subject, body string
		if err := pool.QueryRow(t.Context(), `SELECT to_address, subject, body FROM email_outbox WHERE id = $1`, id).Scan(&addr, &subject, &body); err != nil {
			t.Fatalf("load outbox: %v", err)
		}
		if addr != to || !strings.Contains(subject, `"`+tokenName+`"`) || !strings.Contains(body, "https://admin.example.test/tokens") {
			t.Fatalf("email = %q %q %q, want it sent to %q about %q with a link to /tokens", addr, subject, body, to, tokenName)
		}
		for _, expiry := range expiries {
			stamp := expiry.UTC().Format("2 January 2006 15:04")
			if strings.Contains(body, "expires on "+stamp+" UTC") {
				seen[stamp]++
			}
		}
	}
	for _, expiry := range expiries {
		stamp := expiry.UTC().Format("2 January 2006 15:04")
		if seen[stamp] != 1 {
			t.Fatalf("emails for expiry %s = %d, want 1", stamp, seen[stamp])
		}
	}
}

func TestMailToAMarkedAddressIsDroppedAndNotTriedAgain(t *testing.T) {
	pool := testdb.Open(t)
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	u := newUser(t, pool)
	notify(t, s, u.ID, New{Event: EventTokenExpiring, Title: "Subject", Body: "Body"})
	id := outboxIDs(jobs)[0]
	if err := NewMailWorker(pool, &recordingMailer{err: email.ErrAddressMarked}).Work(t.Context(), mailJob(id, 1)); err != nil {
		t.Errorf("work = %v, want no error to retry", err)
	}
	var status, lastError string
	if err := pool.QueryRow(t.Context(), `SELECT status, last_error FROM email_outbox WHERE id = $1`, id).Scan(&status, &lastError); err != nil || status != "cancelled" || lastError != "" {
		t.Errorf("the mail is %q with error %q, %v, want it cancelled", status, lastError, err)
	}
}
