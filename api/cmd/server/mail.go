package main

import (
	"context"
	"net"
	"strconv"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
	"gocms/api/internal/email"
)

// mailDriver is what MAIL_DRIVER selects. It is nil when MAIL_DRIVER is
// unset: email change requests and password reset emails then answer 503,
// and notifications stay in-app only.
type mailDriver interface {
	Send(ctx context.Context, m email.Message) error
}

func newMailer(cfg config.Config) mailDriver {
	switch cfg.MailDriver {
	case "smtp":
		return &email.SMTP{
			Addr:        net.JoinHostPort(cfg.SMTPHost, strconv.Itoa(cfg.SMTPPort)),
			Username:    cfg.SMTPUsername,
			Password:    cfg.SMTPPassword,
			From:        cfg.MailFrom,
			ImplicitTLS: cfg.SMTPTLS == "tls",
		}
	case "log":
		return email.Log{}
	}
	return nil
}

// authMailer lets the auth workers send through the mail driver.
type authMailer struct{ driver mailDriver }

func (m authMailer) Send(ctx context.Context, msg auth.Mail) error {
	return m.driver.Send(ctx, email.Message{To: msg.To, Subject: msg.Subject, Text: msg.Text, Key: msg.Key, Values: msg.Values})
}
