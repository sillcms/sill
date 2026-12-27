package email

import (
	"bufio"
	"errors"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// answeringSMTP takes one session and gives answer to the command that starts
// with on, or to the message itself when on is ".". An empty answer closes the
// connection. It accepts everything else.
func answeringSMTP(t *testing.T, on, answer string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ready")
		inData := false
		for lines := bufio.NewScanner(conn); lines.Scan(); {
			line := lines.Text()
			switch {
			case inData && line != ".":
			case on != "" && (strings.HasPrefix(line, on) || on == "EHLO" && strings.HasPrefix(line, "HELO")):
				inData = false
				if answer == "" {
					return
				}
				write(answer)
			case line == ".":
				inData = false
				write("250 queued")
			case strings.HasPrefix(line, "EHLO"):
				write("250 AUTH PLAIN")
			case strings.HasPrefix(line, "AUTH"):
				write("235 ok")
			case line == "DATA":
				inData = true
				write("354 go ahead")
			default:
				write("250 ok")
			}
		}
	}()
	return ln.Addr().String()
}

func TestSendTellsARefusedSenderFromOtherRefusals(t *testing.T) {
	const from, to = "news@example.com", "ana@example.com"
	for _, tc := range []struct {
		name, on, answer string
		to               string
		sender           bool
		err              string
	}{
		{"address not allowed", "MAIL", "553 not yours", to, true, "smtp mail from: 553"},
		{"policy at MAIL FROM", "MAIL", "550 5.7.1 Access denied", to, true, "smtp mail from: 550 5.7.1"},
		{"bad form", "MAIL", "501 5.1.7 Bad sender address syntax", to, true, "smtp mail from: 501 5.1.7"},
		{"domain does not exist, for now", "RCPT", "450 4.1.8 <news@example.com>: Sender address rejected: Domain not found", to, true, "smtp mail from: 450 4.1.8"},
		{"Postfix waits for RCPT TO", "RCPT", "553 5.7.1 <news@example.com>: Sender address rejected: not owned by user hunter2", to, true, "smtp mail from: 553 5.7.1"},
		{"Postfix names the account, which gets the mail too", "RCPT", "553 5.7.1 <news@example.com>: Sender address rejected: not owned by user ana@example.com", to, true, "smtp mail from: 553 5.7.1"},
		{"address after the message", ".", "554 Message rejected: Email address is not verified: news@example.com", to, true, "smtp mail from: 554"},
		{"words after the message", ".", "550 The from address does not match a verified identity", to, true, "smtp mail from: 550"},
		{"domain after the message", ".", "550 The example.com domain is not verified.", to, true, "smtp mail from: 550"},
		{"sender that is also the recipient", "RCPT", "553 5.7.1 <news@example.com>: Sender address rejected: not owned", from, true, "smtp mail from: 553 5.7.1"},
		{"sender that ends in the recipient", "RCPT", "553 5.7.1 <news@example.com>: not yours", "s@example.com", true, "smtp mail from: 553 5.7.1"},
		{"Exchange Online", ".", "550 5.7.60 SMTP; Client does not have permissions to send as this sender", to, true, "smtp mail from: 550 5.7.60"},
		{"Exchange Online at MAIL FROM", "MAIL", "550 5.7.60 SMTP; Client does not have permissions to send as this sender", to, true, "smtp mail from: 550 5.7.60"},
		{"Amazon SES", ".", "554 Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: news@example.com", to, true, "smtp mail from: 554"},
		{"Amazon SES with a sender's name", ".", "554 Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: Content Team <news@example.com>", to, true, "smtp mail from: 554"},
		{"Zoho", "RCPT", "553 Relaying disallowed as news@example.com", to, true, "smtp mail from: 553"},
		{"Zoho after the message", ".", "553 Relaying disallowed as news@example.com", to, true, "smtp mail from: 553"},
		{"Zoho without the domain", "MAIL", "553 Relaying disallowed. Invalid Domain", to, true, "smtp mail from: 553"},
		{"QQ Mail", "MAIL", "501 mail from address must be same as authorization user", to, true, "smtp mail from: 501"},
		{"SparkPost", ".", "550 5.7.1 Unconfigured Sending Domain <example.com>", to, true, "smtp mail from: 550 5.7.1"},
		{"DMARC that calls the mail unauthenticated", ".", "550 5.7.26 Unauthenticated email from example.com is not accepted due to domain's DMARC policy", to, true, "smtp mail from: 550 5.7.26"},
		{"SendGrid", ".", "403 You are not authorized to send from that email address", to, true, "smtp mail from: 403"},
		{"Postfix with a table of recipients", "RCPT", "550 5.1.0 <news@example.com>: Sender address rejected: User unknown in local recipient table", to, true, "smtp mail from: 550 5.1.0"},
		{"Postfix without a sign-in", "RCPT", "553 5.7.1 <news@example.com>: Sender address rejected: not logged in", to, true, "smtp mail from: 553 5.7.1"},
		{"Exim", "RCPT", "550-Verification failed for <news@example.com>\r\n550-The mail server does not know this mailbox\r\n550 Sender verify failed", to, true, "smtp mail from: 550"},
		{"DMARC after the message", ".", "550 5.7.509 Access denied, sending domain [example.com] does not pass DMARC verification and has a DMARC policy of reject.", to, true, "smtp mail from: 550 5.7.509"},
		{"address not authorized", "RCPT", "550 <news@example.com> is not authorized here", to, true, "smtp mail from: 550"},

		{"accepted with another code", "MAIL", "251 5.1.8 ok", to, false, "smtp mail: 251 5.1.8"},
		{"unknown recipient that names the sender", "RCPT", "550 5.1.1 User unknown (sender news@example.com)", to, false, "smtp rcpt: 550 5.1.1"},
		{"the same without a status code", "RCPT", "550 No such user (sender news@example.com)", to, false, "smtp rcpt: 550"},
		{"recipient's full mailbox", "RCPT", "552 5.2.2 Over quota, sender news@example.com", to, false, "smtp rcpt: 552 5.2.2"},
		{"recipient that takes no mail from the sender", "RCPT", "550 5.7.1 Recipient does not accept mail from news@example.com", to, false, "smtp rcpt: 550 5.7.1"},
		{"blocked client that names an address", "RCPT", "554 5.7.1 Mail from address 192.0.2.1 blocked", to, false, "smtp rcpt: 554 5.7.1"},
		{"blocked client that names the sender", "RCPT", "554 5.7.1 Client host blocked, sender news@example.com", to, false, "smtp rcpt: 554 5.7.1"},
		{"unverified client that has the domain's name", ".", "550 5.7.1 Client host [example.com] not verified", to, false, "smtp data end: 550 5.7.1"},
		{"unverified greeting that has the domain's name", "DATA", "550 5.7.1 HELO example.com is unverified", to, false, "smtp data: 550 5.7.1"},
		{"blocked content that names the domain", ".", "554 5.7.1 Blocked by policy of example.com", to, false, "smtp data end: 554 5.7.1"},
		{"blocked content that names the sender", ".", "554 5.7.1 Message from news@example.com looks like spam", to, false, "smtp data end: 554 5.7.1"},
		{"content by status code", ".", "554 5.6.0 Bad message from news@example.com", to, false, "smtp data end: 554 5.6.0"},
		{"SES sandbox that refuses the recipient too", ".", "554 Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: news@example.com, ana@example.com", to, false, "smtp data end: 554"},
		{"SES sandbox that refuses the recipient alone", ".", "554 Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: ana@example.com", to, false, "smtp data end: 554"},
		{"relaying refused for the client", "RCPT", "550 5.7.1 Relaying denied", to, false, "smtp rcpt: 550 5.7.1"},
		{"SendGrid without a sign-in", "MAIL", "550 Unauthenticated senders not allowed", to, false, "smtp mail: 550"},

		{"unknown recipient", "RCPT", "550 5.1.1 <ana@example.com>: Recipient address rejected: User unknown", to, false, "smtp rcpt: 550 5.1.1"},
		{"unknown recipient that quotes another server", "RCPT", "550 5.1.1 <ana@example.com>: Recipient address rejected: undeliverable address: host mx.example.net said: 550 5.1.8 <news@example.com>: Sender address rejected: Domain not found", to, false, "smtp rcpt: 550 5.1.1"},
		{"the same with the other server's code", "RCPT", "550 5.1.8 <ana@example.com>: Recipient address rejected: undeliverable address: host mx.example.net said: 550 5.1.8 <news@example.com>: Sender address rejected: Domain not found", to, false, "smtp rcpt: 550 5.1.8"},
		{"unknown recipient at the sender's address", "RCPT", "550 5.1.1 <news@example.com>: User unknown", from, false, "smtp rcpt: 550 5.1.1"},
		{"unknown recipient by domain", "RCPT", "550 No such user at example.com", to, false, "smtp rcpt: 550"},
		{"recipient that ends in the sender", "RCPT", "550 <goodnews@example.com> unknown", "goodnews@example.com", false, "smtp rcpt: 550"},
		{"both addresses", ".", "554 Not verified: news@example.com, ana@example.com", to, false, "smtp data end: 554"},
		{"link in the mail", ".", "554 5.7.1 Blocked: https://admin.example.com/reset#token=s3cret", to, false, "smtp data end: 554 5.7.1"},
		{"spam", ".", "554 5.7.1 Message looks like spam", to, false, "smtp data end: 554 5.7.1"},
		{"sender asked to wait", "MAIL", "450 4.7.1 <news@example.com>: Sender address rejected: try again later", to, false, "smtp mail: 450 4.7.1"},
		{"sign-in needed", "MAIL", "530 5.7.0 Authentication required", to, false, "smtp mail: 530 5.7.0"},
		{"sign-in needed, as a 550", "MAIL", "550 5.7.1 Please authenticate first", to, false, "smtp mail: 550 5.7.1"},
		{"blocked client", "MAIL", "550 5.7.1 Client host [192.0.2.1] blocked", to, false, "smtp mail: 550 5.7.1"},
		{"mailbox full", "MAIL", "552 5.2.2 Quota exceeded", to, false, "smtp mail: 552 5.2.2"},
		{"refused sign-in", "AUTH", "535 5.7.8 Error: news@example.com is not a user", to, false, "smtp auth: 535 5.7.8"},
		{"refused hello", "EHLO", "550 5.7.1 Go away", to, false, "smtp hello: 550 5.7.1"},
		{"no SMTP", "RCPT", "<ana@example.com> what?", to, false, "smtp rcpt: the answer is not SMTP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &SMTP{Addr: answeringSMTP(t, tc.on, tc.answer), Username: "u", Password: "p", From: "News <" + from + ">"}
			err := s.Send(t.Context(), Message{To: tc.to, Subject: "Hi", Text: "x"})
			if err == nil {
				t.Fatal("Send succeeded, want the refusal")
			}
			refusal, ok := errors.AsType[*Refusal](err)
			if got := ok && refusal.Sender; got != tc.sender {
				t.Errorf("counts as a refused sender: %v, want %v", got, tc.sender)
			}
			if err.Error() != tc.err {
				t.Errorf("error = %q, want %q", err, tc.err)
			}
		})
	}
}

func TestAnySuccessAfterTheMessageIsAnAcceptedMail(t *testing.T) {
	for _, answer := range []string{"251 2.0.0 Forwarded", "200 OK"} {
		s := &SMTP{Addr: answeringSMTP(t, ".", answer), From: "news@example.com"}
		if err := s.Send(t.Context(), Message{To: "ana@example.com", Subject: "Hi", Text: "x"}); err != nil {
			t.Errorf("%s: %v, want an accepted mail", answer, err)
		}
	}
}

// A caller that must not send twice may only try again when the server surely did
// not take the mail.
func TestOnlyALostAnswerToTheMessageIsUnconfirmed(t *testing.T) {
	for _, tc := range []struct {
		name, on, answer string
		unconfirmed      bool
	}{
		{"closed after the message", ".", "", true},
		{"garbled answer to the message", ".", "what?", true},
		{"refused message", ".", "554 5.7.1 spam", false},
		{"asked to try later", ".", "451 4.3.0 later", false},
		{"closed before the message", "DATA", "", false},
		{"closed at the recipient", "RCPT", "", false},
	} {
		s := &SMTP{Addr: answeringSMTP(t, tc.on, tc.answer), From: "news@example.com"}
		err := s.Send(t.Context(), Message{To: "ana@example.com", Subject: "Hi", Text: "Hello"})
		if err == nil || errors.Is(err, ErrUnconfirmed) != tc.unconfirmed {
			t.Errorf("%s: %v, unconfirmed %v, want %v", tc.name, err, errors.Is(err, ErrUnconfirmed), tc.unconfirmed)
		}
	}
}

func TestSpamFromADomainWithAPolicyWordInItsNameIsNoRefusedSender(t *testing.T) {
	for _, msg := range []string{"5.7.1 Message from domain unverified.example.com rejected as spam", "5.7.1 The domain unverified.example.com is not verified and sends spam"} {
		if senderRefused(stepDataEnd, &textproto.Error{Code: 554, Msg: msg}, "news@unverified.example.com", "ana@example.org") {
			t.Errorf("%q counts as a refused sender", msg)
		}
	}
}

// The words that rule a refused sender out can be part of its own address.
func TestARefusedSenderCanHaveAnyWordInItsAddress(t *testing.T) {
	const to = "ana@example.org"
	for _, from := range []string{"news@host.example.com", "noreply@auth.example.com", "login@example.com", "Content@Example.com", "mailbox@spam.example.com"} {
		domain := from[strings.LastIndexByte(from, '@')+1:]
		for _, tc := range []struct {
			step, msg string
			sender    bool
		}{
			{stepRcpt, "5.7.1 <" + from + "> is not allowed", true},
			{stepRcpt, "5.7.1 <" + strings.ToUpper(from) + "> is not allowed", true},
			{stepDataEnd, "Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: " + from, true},
			{stepDataEnd, "5.7.1 Domain " + domain + " is not verified", true},
			{stepDataEnd, "5.7.1 Client host [" + domain + "] not verified", false},
			{stepRcpt, "5.7.1 Client host blocked, sender " + from, false},
			{stepRcpt, "5.7.1 Recipient does not accept mail from " + from, false},
			{stepDataEnd, "5.7.1 Message from " + from + " looks like spam", false},
		} {
			if got := senderRefused(tc.step, &textproto.Error{Code: 550, Msg: tc.msg}, from, to); got != tc.sender {
				t.Errorf("%q counts as a refused sender: %v, want %v", tc.msg, got, tc.sender)
			}
		}
	}
}
