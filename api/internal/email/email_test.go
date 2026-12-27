package email

import (
	"bufio"
	"bytes"
	"context"
	"mime"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestFormat(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	raw, err := Format("Site <noreply@example.test>", Message{To: "ana@example.test", Subject: "Token expiring – soon", Text: "Line one\nhttps://admin.example.test/tokens"}, now)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	got := string(raw)
	for _, want := range []string{
		"From: \"Site\" <noreply@example.test>\r\n",
		"To: ana@example.test\r\n",
		"Subject: =?utf-8?q?Token_expiring_=E2=80=93_soon?=\r\n",
		"Date: Thu, 10 Dec 2026 09:30:00 +0000\r\n",
		"Content-Type: text/plain; charset=utf-8\r\n",
		"\r\n\r\nLine one\r\nhttps://admin.example.test/tokens\r\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "@example.test>\r\n") || !strings.Contains(got, "Message-ID: <") {
		t.Errorf("message lacks a Message-ID on the sender's domain:\n%s", got)
	}
}

func TestFormatFoldsALongSubject(t *testing.T) {
	subject := strings.Repeat("信😀", 125)
	raw, err := Format("noreply@example.test", Message{To: "ana@example.test", Subject: subject, Text: "Hi"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		if len(line) > 998 {
			t.Errorf("a line has %d bytes, SMTP allows 998", len(line))
		}
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || got != subject {
		t.Errorf("a mail program reads the subject %q, %v", got, err)
	}
}

func TestFormatEncodesASubjectThatLooksLikeAnEncodedWord(t *testing.T) {
	for _, tc := range []struct{ subject, want string }{
		{"=?utf-8?q?hello?=", "Subject: =?utf-8?b?PT91dGYtOD9xP2hlbGxvPz0=?=\r\n"},
		{"Plain ASCII", "Subject: Plain ASCII\r\n"},
	} {
		raw, err := Format("noreply@example.test", Message{To: "ana@example.test", Subject: tc.subject, Text: "Hi"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), tc.want) {
			t.Errorf("subject %q went out without %q:\n%s", tc.subject, tc.want, raw)
		}
		m, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || got != tc.subject {
			t.Errorf("a mail program reads %q, %v; want %q", got, err, tc.subject)
		}
	}
}

func TestFormatRejectsHeaderInjection(t *testing.T) {
	for _, m := range []Message{
		{To: "ana@example.test\r\nBcc: eve@example.test", Subject: "Hi"},
		{To: "Ana <ana@example.test>", Subject: "Hi"},
		{To: "ana@example.test, eve@example.test", Subject: "Hi"},
		{To: "ana@example.test", Subject: "Hi\r\nBcc: eve@example.test"},
	} {
		if _, err := Format("noreply@example.test", m, time.Now()); err == nil {
			t.Errorf("Format(%+v) succeeded, want an error", m)
		}
	}
}

// fakeSMTP accepts one plain SMTP session without STARTTLS and reports the
// commands and the message data it received. With dropQuit it closes the
// connection on QUIT instead of answering.
func fakeSMTP(t *testing.T, dropQuit bool) (string, <-chan []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan []string, 1)
	go func() {
		var lines []string
		defer func() { got <- lines }()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ready")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			lines = append(lines, line)
			switch {
			case inData && line == ".":
				inData = false
				write("250 queued")
			case inData:
			case strings.HasPrefix(line, "EHLO"):
				write("250 fake")
			case line == "DATA":
				inData = true
				write("354 go ahead")
			case line == "QUIT":
				if !dropQuit {
					write("221 bye")
				}
				return
			default:
				write("250 ok")
			}
		}
	}()
	return ln.Addr().String(), got
}

func TestSMTPSend(t *testing.T) {
	addr, got := fakeSMTP(t, false)
	s := &SMTP{Addr: addr, From: "Site <noreply@example.test>"}
	if err := s.Send(t.Context(), Message{To: "ana@example.test", Subject: "Hello", Text: "Body text"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	session := strings.Join(<-got, "\n")
	for _, want := range []string{"MAIL FROM:<noreply@example.test>", "RCPT TO:<ana@example.test>", "Subject: Hello", "Body text", "QUIT"} {
		if !strings.Contains(session, want) {
			t.Errorf("session lacks %q:\n%s", want, session)
		}
	}
}

func TestSMTPSendRefusesPlaintextToRemoteHost(t *testing.T) {
	addr, got := fakeSMTP(t, false)
	s := &SMTP{
		Addr: "mail.example.test:25",
		From: "noreply@example.test",
		dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	if err := s.Send(t.Context(), Message{To: "ana@example.test", Subject: "Reset", Text: "secret link"}); err == nil {
		t.Fatal("Send succeeded without STARTTLS on a remote host, want an error")
	}
	session := strings.Join(<-got, "\n")
	if strings.Contains(session, "secret link") || strings.Contains(session, "MAIL FROM") {
		t.Errorf("message went out in plaintext:\n%s", session)
	}
}

func TestSMTPSendIgnoresQuitFailureAfterAcceptance(t *testing.T) {
	addr, got := fakeSMTP(t, true)
	s := &SMTP{Addr: addr, From: "noreply@example.test"}
	if err := s.Send(t.Context(), Message{To: "ana@example.test", Subject: "Hello", Text: "Body text"}); err != nil {
		t.Fatalf("Send = %v after the server accepted the message, want nil", err)
	}
	if session := strings.Join(<-got, "\n"); !strings.Contains(session, "QUIT") {
		t.Errorf("session lacks QUIT:\n%s", session)
	}
}

func TestFormatReplyTo(t *testing.T) {
	m := Message{To: "ana@example.test", ReplyTo: "help@example.test", Subject: "Hi"}
	raw, err := Format("noreply@example.test", m, time.Now())
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if !strings.Contains(string(raw), "\r\nReply-To: help@example.test\r\n") {
		t.Errorf("message lacks the Reply-To header:\n%s", raw)
	}
	m.ReplyTo = "help@example.test\r\nBcc: eve@example.test"
	if _, err := Format("noreply@example.test", m, time.Now()); err == nil {
		t.Error("Format took a reply address with a line break, want an error")
	}
}

func TestSMTPSendsFromTheMessagesSender(t *testing.T) {
	addr, got := fakeSMTP(t, false)
	s := &SMTP{Addr: addr, From: "Server <server@example.test>"}
	if err := s.Send(t.Context(), Message{To: "ana@example.test", From: `"News" <news@example.test>`, Subject: "Hi", Text: "x"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	session := strings.Join(<-got, "\n")
	if !strings.Contains(session, "MAIL FROM:<news@example.test>") || !strings.Contains(session, `From: "News" <news@example.test>`) {
		t.Errorf("session does not use the message's sender:\n%s", session)
	}
	if strings.Contains(session, "server@example.test") {
		t.Errorf("session still names the default sender:\n%s", session)
	}
}

func TestReasonKeepsAddressesOut(t *testing.T) {
	for _, tc := range []struct{ err, want string }{
		{"smtp rcpt: 550 5.1.1 <ana@example.test>: Recipient address rejected", "The mail server refused the recipient (550)"},
		{"smtp mail from: 553 5.7.1 <news@example.test>: Sender address rejected", "The mail server refused the sender address (553)"},
		{"smtp mail: 530 5.7.0", "The mail server refused the message (530)"},
		{"smtp auth: 535 5.7.8 Error: authentication failed for user hunter2", "The mail server refused the sign-in (535)"},
		{"smtp dial: dial tcp: lookup mail.internal.example on 10.0.0.2:53: no such host", "Could not connect to the mail server"},
		{"smtp server does not offer STARTTLS", "The mail server does not offer an encrypted connection"},
		{"smtp data end: 554 5.7.1 spam", "The mail server refused the message (554)"},
		{"smtp rcpt: 5501 odd", "The mail server refused the recipient"},
		{"load outbox email: ERROR: relation ana@example.test", "Sill could not prepare the message"},
		{"", "Sill could not prepare the message"},
	} {
		if got := Reason(tc.err); got != tc.want {
			t.Errorf("Reason(%q) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
