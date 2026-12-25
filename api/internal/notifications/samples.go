package notifications

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/email"
)

// InviteRenewal tells an inviter that invitee asked for a new invite.
func InviteRenewal(invitee string) New {
	return New{
		Event: EventInviteRenewal,
		Title: "New invite requested",
		Body:  invitee + " asked for a new invite because theirs has expired.",
		Link:  "/users?tab=invites",
	}
}

// SampleMails holds the email of each notification, with made-up data.
// SignedInAfterFailures is the alert that also goes to people who turned email off.
type SampleMails struct {
	TokenExpiring, InviteRenewal, FailedSignIns, SignedInAfterFailures, DraftsDigest email.Message
}

// Samples writes every email as Notify and DigestMailWorker do, with links to adminURL.
func Samples(adminURL string, now time.Time) SampleMails {
	adminURL = strings.TrimRight(adminURL, "/")
	alert := auth.SignInAlert{FailedAttempts: 5, FirstFailedAt: now, LastFailedAt: now}
	failed := signInAlert(alert)
	alert.SucceededAt = &now
	return SampleMails{
		TokenExpiring:         tokenExpiring(uuid.Nil, "Newsletter export", now.Add(auth.TokenExpiryReminder)).message(adminURL),
		InviteRenewal:         InviteRenewal("sam@example.com").message(adminURL),
		FailedSignIns:         failed.message(adminURL),
		SignedInAfterFailures: signInAlert(alert).message(adminURL),
		DraftsDigest: digestMessage([]content.AgentDraft{
			{Title: "Opening hours for the holidays", Type: "page", Agent: "Writing assistant"},
			{Title: "What we shipped in spring", Type: "post", Agent: "Newsletter export"},
		}, 2, adminURL),
	}
}
