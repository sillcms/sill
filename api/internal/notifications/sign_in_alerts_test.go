package notifications

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestSignInAlertTellsOfTheRunAndOfTheSignIn(t *testing.T) {
	pool := testdb.Open(t)
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	u := newUser(t, pool)
	tell := func(alert auth.SignInAlert) {
		t.Helper()
		if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			return s.NotifySignInAlert(t.Context(), tx, u.ID, alert)
		}); err != nil {
			t.Fatal(err)
		}
	}
	list := func() Page {
		t.Helper()
		page, err := s.List(t.Context(), u.ID, false, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}

	alert := auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, FirstFailedAt: time.Now(), LastFailedAt: time.Now()}
	tell(alert)
	tell(alert)
	first := list()
	if len(first.Items) != 1 || first.Items[0].Event != EventSignInAlert || first.Items[0].Link != "/account/login-history" ||
		first.Items[0].Title != "5 failed sign-ins on your account" {
		t.Fatalf("notifications = %+v", first.Items)
	}
	if _, err := s.MarkRead(t.Context(), u.ID, MarkRead{All: true}); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	alert.SucceededAt = &now
	tell(alert)
	tell(alert)
	second := list()
	if len(second.Items) != 2 || second.UnreadCount != 1 {
		t.Fatalf("after the sign-in: %+v, want a second notification, unread", second)
	}
	if !strings.HasPrefix(second.Items[0].Title, "Someone signed in to your account after 5") {
		t.Errorf("title = %q, want the sign-in named", second.Items[0].Title)
	}
	if got := len(outboxIDs(jobs)); got != 2 {
		t.Errorf("queued %d emails, want one for the run and one for the sign-in", got)
	}
}

func TestSignInMailSurvivesTurningEmailOff(t *testing.T) {
	pool := testdb.Open(t)
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	mailer := &recordingMailer{}
	worker := NewMailWorker(pool, mailer)
	u := newUser(t, pool)
	signedIn := time.Now().Add(-time.Minute)
	off := func() {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO notification_preferences (user_id, email_enabled, email_events)
			VALUES ($1, false, $2) ON CONFLICT (user_id) DO UPDATE SET email_enabled = false, updated_at = now()`,
			u.ID, `{"`+EventSignInAlert+`": false}`); err != nil {
			t.Fatal(err)
		}
	}
	tell := func(succeeded *time.Time) {
		t.Helper()
		if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			return s.NotifySignInAlert(t.Context(), tx, u.ID, auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, SucceededAt: succeeded})
		}); err != nil {
			t.Fatal(err)
		}
	}
	send := func() {
		t.Helper()
		for _, id := range outboxIDs(jobs) {
			job := &river.Job[MailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}}
			for _, args := range jobs.args {
				if m, ok := args.(MailArgs); ok && m.OutboxID == id {
					job.Args = m
				}
			}
			if err := worker.Work(t.Context(), job); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Turned off after the sign-in, both before and after the mail is queued.
	tell(nil)
	tell(&signedIn)
	off()
	tell(&signedIn)
	send()
	if len(mailer.sent) != 2 {
		t.Fatalf("sent %d mails, want both about the sign-in and none about failures alone: %+v", len(mailer.sent), mailer.sent)
	}

	// Email that was already off stays off.
	later := time.Now().Add(time.Second)
	tell(&later)
	send()
	if len(mailer.sent) != 2 {
		t.Errorf("sent %d mails, want no new one", len(mailer.sent))
	}
}
