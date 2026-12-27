package auth

import (
	"fmt"
	"time"

	"gocms/api/internal/mailtexts"
)

// mailTo writes m with its built-in text.
func mailTo(to string, m *mailtexts.Mail, values mailtexts.Values) Mail {
	subject, text := m.BuiltIn(values)
	return Mail{To: to, Subject: subject, Text: text, Key: m.Key, Values: values}
}

func emailChangeNotice(to, newEmail string) Mail {
	return mailTo(to, mailtexts.EmailChangeNotice, mailtexts.Values{"new_email": newEmail})
}

func emailChangeConfirmation(adminURL, newEmail, token string) Mail {
	return mailTo(newEmail, mailtexts.EmailChange, mailtexts.Values{
		"new_email": newEmail,
		"link":      adminURL + "/confirm-email#token=" + token,
		"expires":   fmt.Sprintf("%d hours", int(EmailChangeLifetime.Hours())),
	})
}

// passwordResetMail words the link for someone who asked for it on the sign-in
// page (requested), or else for a user an administrator sent it to.
func passwordResetMail(adminURL, to, token string, requested bool) Mail {
	reason := mailtexts.PasswordResetSent
	if requested {
		reason = mailtexts.PasswordResetRequested
	}
	return mailTo(to, mailtexts.PasswordReset, mailtexts.Values{
		"reason":  reason,
		"link":    adminURL + "/reset-password#token=" + token,
		"expires": fmt.Sprintf("%d minutes", int(ResetTokenLifetime.Minutes())),
	})
}

// inviteMail names inviter as the sender of the invitation, or an
// administrator when inviter is empty. roleName is what the site calls role.
func inviteMail(adminURL, to, token, inviter string, role Role, roleName, note string, expiresAt time.Time) Mail {
	if inviter == "" {
		inviter = "An administrator"
	}
	as := roleName
	switch role {
	case RoleAdministrator, RoleEditor, RoleAuthor:
		as = "an " + string(role)
	case RoleContributor:
		as = "a " + string(role)
	}
	return mailTo(to, mailtexts.Invite, mailtexts.Values{
		"inviter": inviter,
		"role":    as,
		"note":    note,
		"link":    InviteLink(adminURL, token),
		"expires": expiresAt.UTC().Format("2 January 2006 at 15:04 UTC"),
	})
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
		due = fmt.Sprintf("Your role needs it from %s. After that, signing in asks you to set it up first.",
			deadline.UTC().Format("2 January 2006 at 15:04 UTC"))
	default:
		due = "Your role needs it, so your next sign-in asks you to set it up first."
	}
	return mailTo(to, mailtexts.TwoFactorReminder, mailtexts.Values{"deadline": due, "step": step, "link": adminURL + "/account/security"})
}

func twoFactorResetMail(adminURL, to string) Mail {
	return mailTo(to, mailtexts.TwoFactorReset, mailtexts.Values{"link": adminURL + "/account/security"})
}

func oidcAccountConnectedMail(adminURL, to, provider, email string) Mail {
	return mailTo(to, mailtexts.OIDCAccountConnected, mailtexts.Values{
		"provider": provider, "email": email, "link": adminURL + "/account/security",
	})
}

func oidcAccountDisconnectedMail(adminURL, to, provider, email string) Mail {
	return mailTo(to, mailtexts.OIDCAccountDisconnected, mailtexts.Values{
		"provider": provider, "email": email, "link": adminURL + "/account/security",
	})
}
