package notifications

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
)

// NotifySignInAlert is an auth.SignInAlertNotifier. An alert has one
// notification: when a sign-in succeeds after its run was already reported,
// that notification is rewritten and unread again.
func (s *Store) NotifySignInAlert(ctx context.Context, tx pgx.Tx, userID uuid.UUID, alert auth.SignInAlert) error {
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
	}
	created, err := s.Notify(ctx, tx, userID, n)
	if err != nil || created {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE notifications SET title = $3, body = $4, read_at = NULL, created_at = now()
		WHERE user_id = $1 AND dedupe_key = $2`, userID, n.DedupeKey, n.Title, n.Body); err != nil {
		return fmt.Errorf("update sign-in alert notification: %w", err)
	}
	return adminevents.Publish(ctx, tx, adminevents.Event{Type: adminevents.TypeNotification, UserID: &userID})
}
