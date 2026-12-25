package auth

import (
	"fmt"
	"strings"
	"time"
)

func emailChangeNotice(to, newEmail string) Mail {
	return Mail{
		To:      to,
		Subject: "Your sign-in email is about to change",
		Text: fmt.Sprintf("Someone signed in to your account asked to change its email address to %s.\n\n"+
			"Nothing changes until the new address is confirmed. If this was not you, "+
			"sign in, cancel the change and change your password.\n", newEmail),
	}
}

func emailChangeConfirmation(adminURL, newEmail, token string) Mail {
	return Mail{
		To:      newEmail,
		Subject: "Confirm your new sign-in email",
		Text: fmt.Sprintf("Open this link to make %s your sign-in email:\n\n%s/confirm-email#token=%s\n\n"+
			"The link works once and expires in %d hours.\n", newEmail, adminURL, token, int(EmailChangeLifetime.Hours())),
	}
}

// passwordResetMail words the link for someone who asked for it on the sign-in
// page (requested), or else for a user an administrator sent it to.
func passwordResetMail(adminURL, to, token string, requested bool) Mail {
	intro := "An administrator sent you a link to set a new password:"
	if requested {
		intro = "Someone asked to reset the password for this email address. If it was you, set a new password here:"
	}
	return Mail{
		To:      to,
		Subject: "Reset your password",
		Text: fmt.Sprintf("%s\n\n%s/reset-password#token=%s\n\n"+
			"The link works once and expires in %d minutes. If you did not ask for it, ignore this email.\n",
			intro, adminURL, token, int(ResetTokenLifetime.Minutes())),
	}
}

// inviteMail names inviter as the sender of the invitation, or an
// administrator when inviter is empty.
func inviteMail(adminURL, to, token, inviter string, role Role, note string, expiresAt time.Time) Mail {
	if inviter == "" {
		inviter = "An administrator"
	}
	article := "a"
	if role == RoleAdministrator || role == RoleEditor || role == RoleAuthor {
		article = "an"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s invited you to join the site's admin as %s %s.\n\n", inviter, article, role)
	if note != "" {
		fmt.Fprintf(&b, "%s\n\n", note)
	}
	fmt.Fprintf(&b, "Set your name and password here:\n\n%s\n\n", InviteLink(adminURL, token))
	fmt.Fprintf(&b, "The link works once and expires on %s.\n", expiresAt.UTC().Format("2 January 2006 at 15:04 UTC"))
	return Mail{To: to, Subject: "You are invited to join the admin", Text: b.String()}
}

// twoFactorReminderMail names the deadline of someone whose role needs a second
// step; it is nil for anyone else. app tells whether an authenticator app counts
// as one on this site.
func twoFactorReminderMail(adminURL, to string, deadline *time.Time, now time.Time, app bool) Mail {
	step := "Set up an authenticator app"
	if !app {
		step = "Add a passkey"
	}
	var due string
	switch {
	case deadline == nil:
	case deadline.After(now):
		due = fmt.Sprintf("Your role needs it from %s. After that, signing in asks you to set it up first.\n\n",
			deadline.UTC().Format("2 January 2006 at 15:04 UTC"))
	default:
		due = "Your role needs it, so your next sign-in asks you to set it up first.\n\n"
	}
	return Mail{
		To:      to,
		Subject: "Set up two-step verification",
		Text: fmt.Sprintf("An administrator asks you to set up two-step verification for your account. "+
			"Your password alone is then no longer enough to sign in as you.\n\n%s"+
			"%s on your account security page:\n\n%s/account/security\n", due, step, adminURL),
	}
}

func twoFactorResetMail(adminURL, to string) Mail {
	return Mail{
		To:      to,
		Subject: "Your two-step verification was reset",
		Text: fmt.Sprintf("An administrator removed the authenticator app, recovery codes and passkeys from your account "+
			"and signed you out everywhere. Your password did not change.\n\n"+
			"Sign in and set up two-step verification again:\n\n%s/account/security\n\n"+
			"If you did not ask for this, change your password and tell an administrator.\n", adminURL),
	}
}

// SampleMails holds each mail the workers in this package send, with made-up
// people and links that open nothing.
type SampleMails struct {
	PasswordReset, Invite, EmailChange, EmailChangeNotice, TwoFactorReminder, TwoFactorReset Mail
}

// Samples writes every mail as its worker does, with links to adminURL.
func Samples(adminURL string, now time.Time) SampleMails {
	const to, newEmail, token = "sam@example.com", "sam.new@example.com", "example"
	adminURL = strings.TrimRight(adminURL, "/")
	deadline := now.AddDate(0, 0, 14)
	return SampleMails{
		PasswordReset:     passwordResetMail(adminURL, to, token, true),
		Invite:            inviteMail(adminURL, to, token, "Alex Example", RoleEditor, "Welcome to the team!", now.AddDate(0, 0, defaultInviteDays)),
		EmailChange:       emailChangeConfirmation(adminURL, newEmail, token),
		EmailChangeNotice: emailChangeNotice(to, newEmail),
		TwoFactorReminder: twoFactorReminderMail(adminURL, to, &deadline, now, true),
		TwoFactorReset:    twoFactorResetMail(adminURL, to),
	}
}
