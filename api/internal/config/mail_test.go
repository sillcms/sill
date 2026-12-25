package config

import (
	"strings"
	"testing"
)

func TestLoadMailSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MailDriver != "" || cfg.SMTPPort != 587 || cfg.SMTPTLS != "starttls" || cfg.AdminURL != "http://localhost:5173" {
		t.Fatalf("mail defaults = %q %d %q %q", cfg.MailDriver, cfg.SMTPPort, cfg.SMTPTLS, cfg.AdminURL)
	}

	t.Setenv("MAIL_DRIVER", "smtp")
	t.Setenv("SMTP_HOST", "smtp.example.test")
	t.Setenv("SMTP_PORT", "465")
	t.Setenv("SMTP_TLS", "tls")
	t.Setenv("MAIL_FROM", "Site <noreply@example.test>")
	t.Setenv("ADMIN_URL", "https://admin.example.test")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load smtp: %v", err)
	}
	if cfg.SMTPHost != "smtp.example.test" || cfg.SMTPPort != 465 || cfg.SMTPTLS != "tls" || cfg.AdminURL != "https://admin.example.test" {
		t.Fatalf("smtp settings = %q %d %q %q", cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPTLS, cfg.AdminURL)
	}
}

func TestLoadRejectsBadMailSettings(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"unknown driver", map[string]string{"MAIL_DRIVER": "sendmail", "MAIL_FROM": "a@example.test"}},
		{"smtp without host", map[string]string{"MAIL_DRIVER": "smtp", "MAIL_FROM": "a@example.test"}},
		{"smtp without from", map[string]string{"MAIL_DRIVER": "smtp", "SMTP_HOST": "mail"}},
		{"bad tls mode", map[string]string{"MAIL_DRIVER": "smtp", "SMTP_HOST": "mail", "MAIL_FROM": "a@example.test", "SMTP_TLS": "none"}},
		{"bad port", map[string]string{"SMTP_PORT": "70000"}},
		{"log driver in production", map[string]string{"MAIL_DRIVER": "log", "MAIL_FROM": "a@example.test"}},
		{"smtp in production without admin url", map[string]string{"MAIL_DRIVER": "smtp", "SMTP_HOST": "mail", "MAIL_FROM": "a@example.test"}},
		{"sender too long for a mail header", map[string]string{"APP_ENV": "development", "MAIL_DRIVER": "log", "MAIL_FROM": strings.Repeat("信", 100) + " <a@example.test>"}},
		{"relative admin url", map[string]string{"ADMIN_URL": "/admin"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with %v", tc.env)
			}
		})
	}

	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("APP_ENV", "development")
	t.Setenv("MAIL_DRIVER", "log")
	t.Setenv("MAIL_FROM", "a@example.test")
	if _, err := Load(); err != nil {
		t.Fatalf("log driver in development: %v", err)
	}
}
