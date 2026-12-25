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
	badSender   = regexp.MustCompile(`^[45]\.1\.[78]$`)
	senderWords = regexp.MustCompile(`(?i)\b(?:sender|from) (?:address|domain|identity)\b`)
	otherWords  = regexp.MustCompile(`(?i)\b(?:auth\w*|log(?:ged)?[ -]?in|password|credentials?|client|host|helo|ehlo|tls|connection|ip)\b`)
)

func senderRefused(step string, reply *textproto.Error, from, to string) bool {
	afterRcpt := step == stepData || step == stepDataEnd
	if step != stepMail && step != stepRcpt && !afterRcpt {
		return false
	}
	if badSender.MatchString(enhancedCode.FindString(reply.Msg)) {
		return true
	}
	// A 4xx answer asks to try later, which the job queue does.
	if reply.Code < 500 {
		return false
	}
	switch reply.Code {
	case 530, 534, 535, 538: // about the sign-in
		return false
	}
	// Someone can get mail at the address that sends it. An answer with that
	// address alone does not say which of the two it means.
	same := strings.EqualFold(from, to)
	if !same && names(reply.Msg, to) {
		return false
	}
	if senderWords.MatchString(reply.Msg) || !same && names(reply.Msg, from) {
		return true
	}
	if afterRcpt {
		// The recipient was accepted, so a domain by itself is the sender's.
		return names(reply.Msg, from[strings.LastIndexByte(from, '@')+1:])
	}
	// RFC 5321 gives these two codes for an address that MAIL FROM may not use.
	// Some servers turn the client down with them too, and say so.
	return step == stepMail && (reply.Code == 550 || reply.Code == 553) && !otherWords.MatchString(reply.Msg)
}

// names reports whether text has word by itself, not inside a longer address or
// a link.
func names(text, word string) bool {
	return regexp.MustCompile(`(?i)(?:^|[^\w.+@/-])` + regexp.QuoteMeta(word) + `(?:$|[^\w.@/-]|\.(?:$|\W))`).MatchString(text)
}
