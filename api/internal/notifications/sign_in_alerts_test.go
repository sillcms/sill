package notifications

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
