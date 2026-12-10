package main

import "gocms/api/internal/auth"

// newMailer returns the mail transport and the admin app's base URL for links.
// No transport exists yet, so email change requests and password reset emails
// answer 503 and nothing is queued.
func newMailer() (auth.Mailer, string) {
	return nil, ""
}
