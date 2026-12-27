package main

import (
	"context"
	"maps"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
)

type lastMail struct{ email.Message }

func (l *lastMail) Send(_ context.Context, m email.Message) error {
	l.Message = m
	return nil
}

// Without its key and values an account mail goes out with the built-in text,
// whatever an administrator saved.
func TestAuthMailerPassesTheWholeMail(t *testing.T) {
	var got lastMail
	in := auth.Mail{To: "ana@example.com", Subject: "Hi", Text: "Text", Key: "invite", Values: map[string]string{"link": "x"}}
	if err := (authMailer{&got}).Send(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if got.To != in.To || got.Subject != in.Subject || got.Text != in.Text || got.Key != in.Key || !maps.Equal(got.Values, in.Values) {
		t.Errorf("sent %+v, want %+v", got.Message, in)
	}
}
