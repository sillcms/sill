package email

import (
	"regexp"
	"strings"
)

// failures maps the start of a Send error to what an administrator may read
// about it. The error itself can name the mail server's host, and one that an
// older release stored can quote the server, which repeats addresses.
var failures = []struct{ prefix, reason string }{
	{"smtp dial", "Could not connect to the mail server"},
	{"smtp hello", "The mail server did not answer as expected"},
	{"smtp starttls", "Could not set up an encrypted connection to the mail server"},
	{"smtp server does not offer STARTTLS", "The mail server does not offer an encrypted connection"},
	{"smtp auth", "The mail server refused the sign-in"},
	{"smtp mail from", "The mail server refused the sender address"},
	{"smtp mail", "The mail server refused the message"},
	{"smtp rcpt", "The mail server refused the recipient"},
	{"smtp data", "The mail server refused the message"},
	{"smtp write", "The connection to the mail server broke off"},
}

// smtpReply finds the reply code right after the step that failed, as
// net/textproto prints it.
var smtpReply = regexp.MustCompile(`^[a-z ]+: ([245][0-9]{2})\b`)

// Reason names in a few words why a mail was not sent, from the text of the
// error that Send returned. It repeats nothing of that text but an SMTP reply
// code, so it holds no address, host or secret.
func Reason(errText string) string {
	for _, f := range failures {
		if !strings.HasPrefix(errText, f.prefix) {
			continue
		}
		if m := smtpReply.FindStringSubmatch(errText); m != nil {
			return f.reason + " (" + m[1] + ")"
		}
		return f.reason
	}
	return "Sill could not prepare the message"
}
