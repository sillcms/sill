package notifications

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestSiteSwitchStopsMailButNotTheNotification(t *testing.T) {
	pool := testdb.Open(t)
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	mailer := &recordingMailer{}
	worker := NewMailWorker(pool, mailer)
	u := newUser(t, pool)
	turnOff := func(events []string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO email_settings (id, events_off) VALUES (true, $1)
			ON CONFLICT (id) DO UPDATE SET events_off = EXCLUDED.events_off`, events); err != nil {
			t.Fatal(err)
		}
	}
	work := func(id uuid.UUID, ignore bool) {
		t.Helper()
		job := &river.Job[MailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}, Args: MailArgs{OutboxID: id, IgnorePreferences: ignore}}
		if err := worker.Work(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}

	expiring := func() New { return tokenExpiring(uuid.New(), "CI", time.Now().Add(time.Hour)) }
	if !notify(t, s, u.ID, expiring()) || len(outboxIDs(jobs)) != 1 {
		t.Fatalf("with every switch on, queued %d mails, want 1", len(outboxIDs(jobs)))
	}

	turnOff([]string{EventTokenExpiring, EventSignInAlert})
	if !notify(t, s, u.ID, expiring()) {
		t.Error("no notification in the admin while the site's switch is off")
	}
	if n := len(outboxIDs(jobs)); n != 1 {
		t.Errorf("queued %d mails with the switch off, want still 1", n)
	}
	work(outboxIDs(jobs)[0], false)
	if len(mailer.sent) != 0 {
		t.Error("a mail queued before the switch went off was sent")
	}

	notify(t, s, u.ID, InviteRenewal("sam@example.test"))
	if n := len(outboxIDs(jobs)); n != 2 {
		t.Errorf("queued %d mails, want 2: another event's switch is still on", n)
	}

	// The API offers no switch for this event; a row that names it anyway must
	// not silence the alert about a sign-in that worked.
	now := time.Now()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return s.NotifySignInAlert(t.Context(), tx, u.ID, auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, FirstFailedAt: now, LastFailedAt: now, SucceededAt: &now})
	}); err != nil {
		t.Fatal(err)
	}
	ids := outboxIDs(jobs)
	if len(ids) != 3 {
		t.Fatalf("queued %d mails, want 3 with the sign-in alert", len(ids))
	}
	work(ids[2], true)
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "Someone signed in to your account after 5 failed tries" {
		t.Errorf("sent = %+v, want the sign-in alert", mailer.sent)
	}
}
