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

// SampleMails holds each mail the workers in this package send, with made-up
// people and links that open nothing.
type SampleMails struct {
	PasswordReset, Invite, EmailChange, EmailChangeNotice Mail
}

// Samples writes every mail as its worker does, with links to adminURL.
func Samples(adminURL string, now time.Time) SampleMails {
	const to, newEmail, token = "sam@example.com", "sam.new@example.com", "example"
	adminURL = strings.TrimRight(adminURL, "/")
	return SampleMails{
		PasswordReset:     passwordResetMail(adminURL, to, token, true),
		Invite:            inviteMail(adminURL, to, token, "Alex Example", RoleEditor, "Welcome to the team!", now.AddDate(0, 0, defaultInviteDays)),
		EmailChange:       emailChangeConfirmation(adminURL, newEmail, token),
		EmailChangeNotice: emailChangeNotice(to, newEmail),
	}
}
