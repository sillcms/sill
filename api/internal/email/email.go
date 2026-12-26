// Package email delivers plain-text mail through SMTP, or writes it to the
// log in development.
package email

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"gocms/api/internal/logging"
)

// Message is one plain-text email to one recipient. An empty From leaves the
// sender to the driver; an empty ReplyTo sends no such header.
//
// Key names the mail in mailtexts, and Values are what its placeholders stand
// for. With them the email settings put an administrator's own text in the place
// of Subject and Text, which hold the built-in one. The drivers read neither.
//
// MessageID is the Message-ID header without its angle brackets, one of
// NewMessageID. While it is empty, Format makes one.
type Message struct {
	To      string
	From    string
	ReplyTo string
	Subject string
	Text    string
	Key     string
	Values  map[string]string

	MessageID string
}

// NewMessageID makes the id of one mail from address. Nobody can guess it.
func NewMessageID(address string) string {
	id := make([]byte, 16)
	_, _ = rand.Read(id) // crypto/rand.Read never returns an error
	return hex.EncodeToString(id) + "@" + address[strings.LastIndexByte(address, '@')+1:]
}

// SendTimeout bounds a whole SMTP conversation when the caller's context
// has no earlier deadline.
const SendTimeout = 30 * time.Second

// SMTP sends mail through one SMTP server. With ImplicitTLS it speaks TLS
// from the first byte (usually port 465); otherwise it requires STARTTLS,
// except on a loopback host such as a local Mailpit, because mail carries
// sign-in and reset links even when no password is sent.
type SMTP struct {
	Addr        string
	Username    string
	Password    logging.Secret
	From        string
	ImplicitTLS bool

	// dial replaces the plain TCP dial in tests.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// FromLineFits reports whether the From line of a mail from a stays within the
// 998 bytes that SMTP allows on a line. Format does not fold the line.
func FromLineFits(a netmail.Address) bool {
	return len("From: "+a.String()) <= 998
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ErrUnconfirmed is matched by an error of a Send that gave the server the whole
// mail and got no answer it could read. The server may deliver that mail, so
// another Send can make it arrive twice.
var ErrUnconfirmed = errors.New("the mail server did not confirm the mail")

// unconfirmed keeps the text of the error in it, which Reason reads.
type unconfirmed struct{ error }

func (unconfirmed) Is(target error) bool { return target == ErrUnconfirmed }
func (u unconfirmed) Unwrap() error      { return u.error }

// Send delivers m. It returns a *Refusal when the server turns the mail down, and
// an error that matches ErrUnconfirmed when it may have taken the mail.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	sender := s.From
	if m.From != "" {
		sender = m.From
	}
	from, err := netmail.ParseAddress(sender)
	if err != nil {
		return fmt.Errorf("parse sender: %w", err)
	}
	raw, err := Format(sender, m, time.Now())
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return fmt.Errorf("smtp address: %w", err)
	}
	step := func(name string, err error) error { return failed(name, err, from.Address, m.To) }
	ctx, cancel := context.WithTimeout(ctx, SendTimeout)
	defer cancel()
	var conn net.Conn
	if s.ImplicitTLS {
		d := &tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
		conn, err = d.DialContext(ctx, "tcp", s.Addr)
	} else {
		dial := s.dial
		if dial == nil {
			dial = (&net.Dialer{}).DialContext
		}
		conn, err = dial(ctx, "tcp", s.Addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("smtp deadline: %w", err)
		}
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return step("smtp hello", err)
	}
	defer func() { _ = c.Close() }()
	// Without this call, the next command returns the refusal of a hello as its own.
	if err := c.Hello("localhost"); err != nil {
		return step("smtp hello", err)
	}
	if !s.ImplicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return step("smtp starttls", err)
			}
		} else if !isLoopback(host) {
			return errors.New("smtp server does not offer STARTTLS")
		}
	}
	if s.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.Username, string(s.Password), host)); err != nil {
			return step("smtp auth", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return step(stepMail, err)
	}
	if err := c.Rcpt(m.To); err != nil {
		return step(stepRcpt, err)
	}
	w, err := c.Data()
	if err != nil {
		return step(stepData, err)
	}
	if _, err := w.Write(raw); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		// net/smtp takes only 250 here, but RFC 5321 makes every 2xx a success. As
		// a failure it would send the mail twice.
		reply, ok := errors.AsType[*textproto.Error](err)
		if !ok {
			return unconfirmed{step(stepDataEnd, err)}
		}
		if reply.Code/100 != 2 {
			return step(stepDataEnd, err)
		}
	}
	// The server has accepted the message; a failed QUIT must not cause a
	// retry that delivers it again.
	_ = c.Quit()
	return nil
}

// ErrAddressMarked is matched by the error of a notification that is not sent,
// because mail to its address came back or was marked as spam. Another try would
// end the same way.
var ErrAddressMarked = errors.New("mail to this address came back or was marked as spam")

// Log writes each message, body included, to the log instead of sending it.
// It is for development only: bodies can hold sign-in and reset links.
type Log struct{}

func (Log) Send(ctx context.Context, m Message) error {
	slog.InfoContext(ctx, "email logged", "event", "email.logged", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// encodedSubject encodes even an ASCII subject that itself starts like an
// encoded-word: mime leaves it unchanged, and a mail program would decode it.
func encodedSubject(subject string) string {
	encoded := mime.QEncoding.Encode("utf-8", subject)
	if encoded != subject || !strings.Contains(subject, "=?") {
		return encoded
	}
	var out strings.Builder
	for len(subject) > 0 {
		// 45 bytes become 60 base64 characters, inside the 75 an encoded-word may take.
		n := min(len(subject), 45)
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString("=?utf-8?b?")
		out.WriteString(base64.StdEncoding.EncodeToString([]byte(subject[:n])))
		out.WriteString("?=")
		subject = subject[n:]
	}
	return out.String()
}

// Format renders m as an RFC 5322 message from the given sender, with CRLF line
// endings. It rejects a recipient or reply address that is not a single bare
// address, and a subject or sender with a line break: each could add headers.
func Format(from string, m Message, now time.Time) ([]byte, error) {
	to, err := netmail.ParseAddress(m.To)
	if err != nil || to.Address != m.To {
		return nil, errors.New("recipient must be a single email address")
	}
	if strings.ContainsAny(m.Subject+m.MessageID, "\r\n") || strings.ContainsAny(from, "\r\n") {
		return nil, errors.New("headers must not contain line breaks")
	}
	sender, err := netmail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("parse sender: %w", err)
	}
	if m.ReplyTo != "" {
		if a, err := netmail.ParseAddress(m.ReplyTo); err != nil || a.Address != m.ReplyTo {
			return nil, errors.New("reply address must be a single email address")
		}
	}
	id := m.MessageID
	if id == "" {
		id = NewMessageID(sender.Address)
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", sender.String())
	fmt.Fprintf(&b, "To: %s\r\n", m.To)
	if m.ReplyTo != "" {
		fmt.Fprintf(&b, "Reply-To: %s\r\n", m.ReplyTo)
	}
	// Encode puts a long subject on one line, which can pass the 998 bytes that
	// SMTP allows. A header may go on after a line break and a space.
	subject := strings.ReplaceAll(encodedSubject(m.Subject), "?= =?", "?=\r\n =?")
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s>\r\n", id)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	qp := quotedprintable.NewWriter(&b)
	text := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n")
	if _, err := qp.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	b.WriteString("\r\n")
	return b.Bytes(), nil
}
