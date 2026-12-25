package notifications

import (
	"errors"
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

// Whoever signed in can change the preferences, at any time, so none of them
// holds back the mail about that sign-in. The mail about failures alone follows them.
func TestSignInMailIgnoresThePreferences(t *testing.T) {
	quiet := &QuietHours{Start: "22:00", End: "07:00", TimeZone: "UTC"}
	for _, tt := range []struct {
		name        string
		preferences Preferences
	}{
		{"email off", Preferences{}},
		{"quiet hours", Preferences{EmailEnabled: true, QuietHours: quiet}},
		{"email off and quiet hours", Preferences{QuietHours: quiet}},
	} {
		for _, saved := range []string{"before", "after"} {
			t.Run(tt.name+", saved "+saved+" the mail is queued", func(t *testing.T) {
				pool := testdb.Open(t)
				jobs := &recordingJobs{}
				s := NewStore(pool, "https://admin.example.test")
				s.SetEmailJobs(jobs)
				mailer := &recordingMailer{}
				worker := NewMailWorker(pool, mailer)
				worker.now = func() time.Time { return time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC) }
				u := newUser(t, pool)
				save := func() {
					t.Helper()
					if _, err := s.PutPreferences(t.Context(), u.ID, tt.preferences); err != nil {
						t.Fatal(err)
					}
				}

				if saved == "before" {
					save()
				}
				signedIn := time.Now()
				for _, succeeded := range []*time.Time{nil, &signedIn} {
					alert := auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, SucceededAt: succeeded}
					if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
						return s.NotifySignInAlert(t.Context(), tx, u.ID, alert)
					}); err != nil {
						t.Fatal(err)
					}
				}
				if saved == "after" {
					save()
				}
				for _, args := range jobs.args {
					job := &river.Job[MailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}, Args: args.(MailArgs)}
					var snooze *rivertype.JobSnoozeError
					if err := worker.Work(t.Context(), job); err != nil && !errors.As(err, &snooze) {
						t.Fatal(err)
					}
				}
				if len(mailer.sent) != 1 || !strings.HasPrefix(mailer.sent[0].Subject, "Someone signed in") {
					t.Errorf("sent %+v, want only the mail about the sign-in", mailer.sent)
				}
			})
		}
	}
}

func TestSignInMailNeedsAnActiveAccount(t *testing.T) {
	pool := testdb.Open(t)
	jobs := &recordingJobs{}
	s := NewStore(pool, "https://admin.example.test")
	s.SetEmailJobs(jobs)
	u := newUser(t, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return s.NotifySignInAlert(t.Context(), tx, u.ID, auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, SucceededAt: &now})
	}); err != nil {
		t.Fatal(err)
	}
	if got := len(outboxIDs(jobs)); got != 0 {
		t.Errorf("queued %d emails for a deactivated account, want 0", got)
	}
}
