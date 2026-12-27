package notifications

import (
	"context"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/mailtexts"
)

// NotifySignInAlert is an auth.SignInAlertNotifier. A sign-in that succeeds
// after the run gets its own notification, and so its own email: whoever just
// signed in can clear the one in the admin.
func (s *Store) NotifySignInAlert(ctx context.Context, tx pgx.Tx, userID uuid.UUID, alert auth.SignInAlert) error {
	_, err := s.Notify(ctx, tx, userID, signInAlert(alert))
	return err
}

func signInAlert(alert auth.SignInAlert) New {
	m := mailtexts.FailedSignIns
	if alert.SucceededAt != nil {
		m = mailtexts.SignedInAfterFailures
	}
	n := fromMail(m, EventSignInAlert, "/account/login-history", mailtexts.Values{"count": strconv.FormatInt(alert.FailedAttempts, 10)})
	n.DedupeKey = "sign-in-alert:" + alert.ID.String()
	if alert.SucceededAt != nil {
		n.DedupeKey += ":signed-in"
		// Whoever signed in can change the preferences too.
		n.ignorePreferences = true
	}
	return n
}
