package notifications

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
)

// NotifySignInAlert is an auth.SignInAlertNotifier. A sign-in that succeeds
// after the run gets its own notification, and so its own email: whoever just
// signed in can clear the one in the admin.
func (s *Store) NotifySignInAlert(ctx context.Context, tx pgx.Tx, userID uuid.UUID, alert auth.SignInAlert) error {
	_, err := s.Notify(ctx, tx, userID, signInAlert(alert))
	return err
}

func signInAlert(alert auth.SignInAlert) New {
	n := New{
		Event:     EventSignInAlert,
		Title:     fmt.Sprintf("%d failed sign-ins on your account", alert.FailedAttempts),
		Body:      "Someone got the sign-in to your account wrong several times in a row. If it was not you, change your password.",
		Link:      "/account/login-history",
		DedupeKey: "sign-in-alert:" + alert.ID.String(),
	}
	if alert.SucceededAt != nil {
		n.Title = fmt.Sprintf("Someone signed in to your account after %d failed tries", alert.FailedAttempts)
		n.Body = "If it was not you, change your password now. That signs out every other device."
		n.DedupeKey += ":signed-in"
		// Whoever signed in can change the preferences too.
		n.ignorePreferences = true
	}
	return n
}
