package mailtexts

// The mails below are in display order. A key is stored with an edited text and
// in the email settings' switches, so it never changes. The keys of notifications
// are their events.
var (
	PasswordReset = add(Mail{
		Key: "password_reset", Name: "Password reset",
		Group:       Access,
		Description: "The link to set a new password, asked for on the sign-in page or sent by an administrator.",
		Subject:     "Reset your password",
		Text: "{reason}\n\n{link}\n\n" +
			"The link works once and expires in {expires}. If you did not ask for it, ignore this email.\n",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address to set a new password", Sample: sampleAdmin + "/reset-password#token=example", Required: true, Link: true},
			{Name: "reason", Description: "Who asked for the link, the person or an administrator, as a sentence", Sample: PasswordResetRequested, TextOnly: true},
			{Name: "expires", Description: "How long the link works", Sample: "60 minutes"},
		},
	})
	Invite = add(Mail{
		Key: "invite", Name: "Invitation",
		Group:       Access,
		Description: "The link to join the admin.",
		Subject:     "You are invited to join the admin",
		Text: "{inviter} invited you to join the site's admin as {role}.\n\n{note}\n\n" +
			"Set your name and password here:\n\n{link}\n\nThe link works once and expires on {expires}.\n",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address to join the admin", Sample: sampleAdmin + "/accept-invite#token=example", Required: true, Link: true},
			{Name: "inviter", Description: "The name of whoever sent the invitation", Sample: "Alex Example"},
			{Name: "role", Description: "The role that the person gets, such as “an editor”, or the name of a custom role", Sample: "an editor"},
			{Name: "note", Description: "The note of whoever sent the invitation. It can be empty", Sample: "Welcome to the team!", TextOnly: true},
			{Name: "expires", Description: "When the link stops working", Sample: "8 January 2030 at 09:30 UTC"},
		},
	})
	EmailChange = add(Mail{
		Key: "email_change", Name: "Confirm a new address",
		Group:       Access,
		Description: "The link that confirms a new sign-in address. It goes to the new address.",
		Subject:     "Confirm your new sign-in email",
		Text: "Open this link to make {new_email} your sign-in email:\n\n{link}\n\n" +
			"The link works once and expires in {expires}.\n",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address that confirms the change", Sample: sampleAdmin + "/confirm-email#token=example", Required: true, Link: true},
			{Name: "new_email", Description: "The new address", Sample: "sam.new@example.com"},
			{Name: "expires", Description: "How long the link works", Sample: "24 hours"},
		},
	})
	EmailChangeNotice = add(Mail{
		Key: "email_change_notice", Name: "Address about to change",
		Group:       Access,
		Description: "Tells the old address that someone asked to change it.",
		Subject:     "Your sign-in email is about to change",
		Text: "Someone signed in to your account asked to change its email address to {new_email}.\n\n" +
			"Nothing changes until the new address is confirmed. If this was not you, " +
			"sign in, cancel the change and change your password.\n",
		Placeholders: []Placeholder{
			{Name: "new_email", Description: "The new address", Sample: "sam.new@example.com", Required: true},
		},
	})
	TwoFactorReminder = add(Mail{
		Key: "two_factor_reminder", Name: "Two-step reminder",
		Group:       Access,
		Description: "Asks someone to set up two-step verification, sent by an administrator from the users list.",
		Subject:     "Set up two-step verification",
		Text: "An administrator asks you to set up two-step verification for your account. " +
			"Your password alone is then no longer enough to sign in as you.\n\n{deadline}\n\n" +
			"{step} on your account security page:\n\n{link}\n",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address of the account security page", Sample: sampleAdmin + "/account/security", Required: true, Link: true},
			{Name: "deadline", Description: "From when the person’s role needs it, in one or two sentences. Empty when it doesn’t", Sample: "Your role needs it from 15 January 2030 at 09:30 UTC. After that, signing in asks you to set it up first.", TextOnly: true},
			{Name: "step", Description: "What to do: “Set up an authenticator app”, or “Add a passkey” where the app doesn’t count", Sample: "Set up an authenticator app", TextOnly: true},
		},
	})
	TwoFactorReset = add(Mail{
		Key: "two_factor_reset", Name: "Two-step verification reset",
		Group:       Access,
		Description: "Tells someone that an administrator removed their authenticator app and passkeys.",
		Subject:     "Your two-step verification was reset",
		Text: "An administrator removed the authenticator app, recovery codes and passkeys from your account " +
			"and signed you out everywhere. Your password did not change.\n\n" +
			"Sign in and set up two-step verification again:\n\n{link}\n\n" +
			"If you did not ask for this, change your password and tell an administrator.\n",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address of the account security page", Sample: sampleAdmin + "/account/security", Required: true, Link: true},
		},
	})
	OIDCAccountConnected = add(Mail{
		Key: "oidc_account_connected", Name: "Connected account added",
		Group:       Access,
		Description: "Tells someone that a single sign-on account was connected to their account.",
		Subject:     "A connected account was added",
		Text: "The {provider} account {email} was connected to your account. " +
			"If this was not you, disconnect it and change your password.\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "provider", Description: "The single sign-on provider's name", Sample: "Google", Required: true},
			{Name: "email", Description: "The email address the provider gave", Sample: "sam@example.com", Required: true},
			{Name: "link", Description: "The address of the account security page", Sample: sampleAdmin + "/account/security", Required: true, Link: true},
		},
	})
	OIDCAccountDisconnected = add(Mail{
		Key: "oidc_account_disconnected", Name: "Connected account removed",
		Group:       Access,
		Description: "Tells someone that a single sign-on account was disconnected from their account.",
		Subject:     "A connected account was removed",
		Text: "The {provider} account {email} was disconnected from your account. " +
			"If this was not you, change your password.\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "provider", Description: "The single sign-on provider's name", Sample: "Google", Required: true},
			{Name: "email", Description: "The email address the provider gave", Sample: "sam@example.com", Required: true},
			{Name: "link", Description: "The address of the account security page", Sample: sampleAdmin + "/account/security", Required: true, Link: true},
		},
	})
	FailedSignIns = add(Mail{
		Key: "sign_in.suspicious", Name: "Failed sign-ins",
		Group:       Access,
		Description: "Tells someone about several failed sign-ins in a row on their account, unless they turned their own email off.",
		Subject:     "{count} failed sign-ins on your account",
		Text: "Someone got the sign-in to your account wrong several times in a row. " +
			"If it was not you, change your password.\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address of the person’s login history", Sample: sampleAdmin + "/account/login-history", Required: true, Link: true},
			{Name: "count", Description: "How many sign-ins failed", Sample: "5"},
		},
	})
	// SignedInAfterFailures ignores a person's own choices. It shares its event
	// with FailedSignIns.
	SignedInAfterFailures = add(Mail{
		Key: "sign_in.after_failures", Name: "Sign-in after failed tries",
		Group:       Access,
		Description: "Tells someone that a sign-in worked after several failed ones, also when they turned their own email off.",
		Subject:     "Someone signed in to your account after {count} failed tries",
		Text:        "If it was not you, change your password now. That signs out every other device.\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "link", Description: "The address of the person’s login history", Sample: sampleAdmin + "/account/login-history", Required: true, Link: true},
			{Name: "count", Description: "How many sign-ins failed before", Sample: "5"},
		},
	})
	TokenExpiring = add(Mail{
		Key: "token.expiring", Name: "API token expires soon",
		Group:       Notice,
		Description: "Reminds the owner of an API token a week before it expires.",
		Subject:     `Your API token "{token}" expires soon`,
		Text:        `Your API token "{token}" expires on {expires}. Create a new token before then if you still need one.` + "\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "token", Description: "The name of the token", Sample: "Newsletter export", Required: true},
			{Name: "expires", Description: "When the token expires", Sample: "8 January 2030 09:30 UTC"},
			{Name: "link", Description: "The address of the API tokens page", Sample: sampleAdmin + "/tokens", Link: true},
		},
	})
	InviteRenewal = add(Mail{
		Key: "invite.renewal_requested", Name: "New invite requested",
		Group:       Notice,
		Description: "Tells whoever sent an invite that it expired and that the invitee asked for a new one.",
		Subject:     "New invite requested",
		Text:        "{invitee} asked for a new invite because theirs has expired.\n\n{link}",
		Placeholders: []Placeholder{
			{Name: "invitee", Description: "The address of whoever asks", Sample: "sam@example.com", Required: true},
			{Name: "link", Description: "The address of the list of invites", Sample: sampleAdmin + "/users?tab=invites", Link: true},
		},
	})
	DraftsDigest = add(Mail{
		Key: "drafts.digest", Name: "Drafts left by agents",
		Group:       Notice,
		Description: "Lists the drafts that agents left for review, every day at 08:00 in the site’s time zone. It goes only to people who turned it on for themselves.",
		Subject:     "{summary}",
		Text: "{intro}\n\n{drafts}\n\nYou get this mail because you turned it on. " +
			"To stop it, change your email preferences:\n{preferences_link}",
		Placeholders: []Placeholder{
			{Name: "drafts", Description: "The list: the title, type, agent and link of each draft, and how many more there are", Required: true, HasLinks: true, TextOnly: true,
				Sample: "Opening hours for the holidays\npage, left by Writing assistant\n" + sampleAdmin + "/entries/1\n\n" +
					"What we shipped in spring\npost, left by Newsletter export\n" + sampleAdmin + "/entries/2"},
			{Name: "preferences_link", Description: "The address where the person turns this mail off", Sample: sampleAdmin + "/notifications?view=preferences", Required: true, Link: true},
			{Name: "count", Description: "How many drafts wait", Sample: "2"},
			{Name: "summary", Description: "How many drafts wait, as a short line", Sample: "2 drafts from agents wait for review"},
			{Name: "intro", Description: "How many drafts wait, as a sentence", Sample: "Agents left 2 drafts that wait for review.", TextOnly: true},
		},
	})
)

// PasswordResetRequested and PasswordResetSent are the values of {reason} in
// PasswordReset.
const (
	PasswordResetRequested = "Someone asked to reset the password for this email address. If it was you, set a new password here:"
	PasswordResetSent      = "An administrator sent you a link to set a new password:"
)
