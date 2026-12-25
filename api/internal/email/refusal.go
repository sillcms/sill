package email

import (
	"errors"
	"fmt"
	"net/textproto"
	"regexp"
	"strings"
)

// Refusal is an answer by which the mail server turned a mail down. Its Error
// has the step, the reply code and the enhanced status code. It leaves out the
// server's words, which can repeat the recipient or a link from the mail.
type Refusal struct {
	Code int
	// Sender is true when the answer is about the sender address, and not about
	// the recipient, the sign-in or the connection.
	Sender bool
	text   string
}

func (r *Refusal) Error() string { return r.text }

// The steps of a Send that follow the sign-in.
const (
	stepMail    = "smtp mail"
	stepRcpt    = "smtp rcpt"
	stepData    = "smtp data"
	stepDataEnd = "smtp data end"
)

// failed describes err, which the step of a Send from one address to another
// returned. A refusal of the sender reads "smtp mail from" whatever the step,
// because servers such as Postfix give it only after RCPT TO.
func failed(step string, err error, from, to string) error {
	var reply *textproto.Error
	var garbled textproto.ProtocolError
	switch {
	case errors.As(err, &reply):
		r := &Refusal{Code: reply.Code, Sender: senderRefused(step, reply, from, to)}
		if r.Sender {
			step = "smtp mail from"
		}
		r.text = strings.TrimSpace(fmt.Sprintf("%s: %d %s", step, reply.Code, enhancedCode.FindString(reply.Msg)))
		return r
	case errors.As(err, &garbled):
		return fmt.Errorf("%s: the answer is not SMTP", step)
	}
	return fmt.Errorf("%s: %w", step, err)
}

var (
	// enhancedCode is the status code of RFC 3463 that can start an answer.
	enhancedCode = regexp.MustCompile(`^[245]\.\d{1,3}\.\d{1,3}\b`)
	// badSender is that code for a bad sender address: its form or its domain.
	badSender = regexp.MustCompile(`^[45]\.1\.[78]$`)
	// otherCode is that code for the recipient's address or mailbox, the mail
	// system, the network or the content.
	otherCode = regexp.MustCompile(`^5\.(?:1\.(?:[1-6]|10)|2\.[1-4]|[346]\.\d+)$`)
	// forbiddenSender is how Exchange Online, SendGrid, Amazon SES, Zoho, QQ Mail and
	// SparkPost say that the account may not send from the address. SendGrid does so
	// with a 403.
	// https://github.com/MicrosoftDocs/SupportArticles-docs/blob/main/Exchange/ExchangeOnline/email-delivery/fix-issues-with-printers-scanners-and-lob-applications-that-send-email-using-off.md
	// https://github.com/sendgrid/docs/blob/develop/content/docs/for-developers/sending-email/smtp-errors-and-troubleshooting.md
	// https://docs.aws.amazon.com/ses/latest/dg/troubleshoot-smtp.html
	// https://github.com/wger-project/docker/issues/35 (Zoho)
	// https://github.com/umputun/remark42/issues/1735 (QQ Mail)
	// https://github.com/SparkPost/support-docs/blob/main/content/docs/faq/error-messages-smtp.md
	forbiddenSender = regexp.MustCompile(`(?i)\bpermissions to send as this sender\b|\bnot authorized to send from that email address\b|\bemail address is not verified\b|\brelaying disallowed(?: as\b|[.,] invalid domain\b)|\bmust be (?:the )?same as authorization user\b|\bunconfigured sending domain\b`)
	// rejectedSender is how Postfix and Exim start or end such an answer. The rest
	// can speak of anything, such as a "recipient table" or "not logged in".
	// https://github.com/vdukhovni/postfix/blob/master/postfix/src/smtpd/smtpd_check.c
	// https://github.com/Exim/exim/blob/master/src/src/acl.c
	rejectedSender = regexp.MustCompile(`(?i)\bsender address rejected:|\bsender verify failed\b`)
	// rejectedRecipient is how Postfix starts an answer about the recipient, which
	// can go on with the status code and the words of the recipient's server.
	rejectedRecipient = regexp.MustCompile(`(?i)\brecipient address rejected:`)
	senderWords       = regexp.MustCompile(`(?i)\b(?:sender|from) (?:address|domain|identity)\b`)
	domainWords       = regexp.MustCompile(`(?i)\b(?:not |un)verified\b|\bnot allowed to send\b|\bdmarc\b`)
	recipientWords    = regexp.MustCompile(`(?i)\b(?:recipient|mailbox|user unknown|unknown user|no such user)\b`)
	// notDomain are words about the server that connects, which can have the domain's
	// name, or about the content. A DMARC refusal can say "unauthenticated".
	notDomain = regexp.MustCompile(`(?i)\b(?:client|host|helo|ehlo|content|spam|virus|malware|phishing)\b`)
	// otherWords are about the sign-in, the client or the content.
	otherWords = regexp.MustCompile(`(?i)\b(?:auth|(?:un)?authenticat\w*|authorization|log(?:ged)?[ -]?in|password|credentials?|client|host|helo|ehlo|tls|connection|relay\w*|ip|\d{1,3}(?:\.\d{1,3}){3}|content|spam|virus|malware|phishing)\b`)
)

func senderRefused(step string, reply *textproto.Error, from, to string) bool {
	afterRcpt := step == stepData || step == stepDataEnd
	if step != stepMail && step != stepRcpt && !afterRcpt {
		return false
	}
	// net/smtp also returns a success that is not the one it expects.
	if reply.Code < 400 {
		return false
	}
	if rejectedRecipient.MatchString(reply.Msg) {
		return false
	}
	code := enhancedCode.FindString(reply.Msg)
	if badSender.MatchString(code) {
		return true
	}
	// Someone can get mail at the address that sends it. An answer with that
	// address alone does not say which of the two it means.
	// Postfix can name the account that signed in, which may be the recipient too.
	same := strings.EqualFold(from, to)
	if !same && names(reply.Msg, to) && (reply.Code < 500 || !rejectedSender.MatchString(reply.Msg)) {
		return false
	}
	if forbiddenSender.MatchString(reply.Msg) {
		return true
	}
	// Any other 4xx answer asks to try later, which the job queue does.
	if reply.Code < 500 {
		return false
	}
	switch reply.Code {
	case 530, 534, 535, 538: // about the sign-in
		return false
	}
	if rejectedSender.MatchString(reply.Msg) {
		return true
	}
	// The words below can be part of the sender's own address.
	address := strings.ToLower(from)
	domain := address[strings.LastIndexByte(address, '@')+1:]
	rest := strings.NewReplacer(address, " ", domain, " ").Replace(strings.ToLower(reply.Msg))
	// At MAIL FROM the server knows no recipient yet.
	if step != stepMail && (otherCode.MatchString(code) || recipientWords.MatchString(rest)) {
		return false
	}
	// The recipient was accepted, so a domain by itself is the sender's.
	if afterRcpt && domainWords.MatchString(rest) && !notDomain.MatchString(rest) && names(reply.Msg, domain) {
		return true
	}
	if otherWords.MatchString(rest) {
		return false
	}
	if senderWords.MatchString(reply.Msg) || !same && names(reply.Msg, from) {
		return true
	}
	// RFC 5321 gives these two codes for an address that MAIL FROM may not use.
	return step == stepMail && (reply.Code == 550 || reply.Code == 553)
}

// names reports whether text has word by itself, not inside a longer address or
// a link.
func names(text, word string) bool {
	return regexp.MustCompile(`(?i)(?:^|[^\w.+@/-])` + regexp.QuoteMeta(word) + `(?:$|[^\w.@/-]|\.(?:$|\W))`).MatchString(text)
}
