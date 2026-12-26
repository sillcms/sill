package emailsettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
)

var (
	// ErrNoText refuses a key that names no mail.
	ErrNoText = db.NotFound("there is no such mail")
	// ErrStaleText refuses to change a text that changed after the caller read it.
	ErrStaleText = db.Conflict("the text of this mail changed since it was read")
)

// Text is what one mail says, with its placeholders. While Edited is false it is
// the built-in text; UpdatedAt is 1970-01-01 until a first edit or restore.
// Problem says why an edited text cannot be sent: a later version of Sill can
// need a placeholder that it lacks, or drop one that it has. The mail then goes
// out with the built-in text.
type Text struct {
	Key            string        `json:"key"`
	Name           string        `json:"name"`
	Description    string        `json:"description"`
	Subject        string        `json:"subject"`
	Text           string        `json:"text"`
	Edited         bool          `json:"edited"`
	Problem        *string       `json:"problem"`
	Placeholders   []Placeholder `json:"placeholders"`
	UpdatedAt      time.Time     `json:"updated_at"`
	UpdatedByName  *string       `json:"updated_by_name"`
	UpdatedByEmail *string       `json:"updated_by_email"`
}

// Placeholder is a name in braces that a text can use. TextOnly keeps it out of
// the subject.
type Placeholder struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Sample      string `json:"sample"`
	Required    bool   `json:"required"`
	TextOnly    bool   `json:"text_only"`
}

// TextInput is an edited text. UpdatedAt is the one its caller read, or nil to
// skip the check for a newer save.
type TextInput struct {
	Subject   string     `json:"subject"`
	Text      string     `json:"text"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// never is the UpdatedAt of a text that nobody edited or restored.
var never = time.Unix(0, 0).UTC()

type savedText struct {
	Key, Subject, Text string
	UpdatedAt          time.Time
	Edited             bool
	UpdatedByName      *string
	UpdatedByEmail     *string
}

// savedTexts returns the saved text of the mail called key, or of every mail
// when key is empty, by key.
func (s *Store) savedTexts(ctx context.Context, key string) (map[string]savedText, error) {
	rows, err := s.pool.Query(ctx, `SELECT t.key, t.subject, t.text, t.updated_at, t.edited, u.name, u.email
		FROM email_texts t LEFT JOIN users u ON u.id = t.updated_by WHERE $1 IN ('', t.key)`, key)
	if err != nil {
		return nil, fmt.Errorf("load mail texts: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[savedText])
	if err != nil {
		return nil, fmt.Errorf("load mail texts: %w", err)
	}
	texts := make(map[string]savedText, len(list))
	for _, t := range list {
		texts[t.Key] = t
	}
	return texts, nil
}

// worded puts the edited text of m in the place of the built-in one and reports
// whether it did. A text that cannot be sent never holds back the mail: m then
// keeps the built-in one, and the log says so once for each save of the text.
func (s *Store) worded(ctx context.Context, m email.Message, texts map[string]savedText) (email.Message, bool) {
	t, saved := texts[m.Key]
	mail := mailtexts.Find(m.Key)
	if !saved || !t.Edited || mail == nil {
		return m, false
	}
	if err := mail.Check(t.Subject, t.Text); err != nil {
		if _, logged := s.unusable.LoadOrStore(fmt.Sprint(t.Key, t.UpdatedAt.UnixMicro()), true); !logged {
			slog.WarnContext(ctx, "edited mail text not usable, built-in text sent", "event", "email.text_not_usable", "mail", t.Key, "err", err)
		}
		return m, false
	}
	m.Subject, m.Text = mail.Fill(t.Subject, t.Text, m.Values)
	return m, true
}

func (s *Store) text(mail *mailtexts.Mail, texts map[string]savedText) Text {
	samples := mail.Samples(s.cfg.AdminURL)
	t := Text{
		Key: mail.Key, Name: mail.Name, Description: mail.Description,
		Subject: mail.Subject, Text: mail.Text, UpdatedAt: never,
	}
	for _, p := range mail.Placeholders {
		t.Placeholders = append(t.Placeholders, Placeholder{
			Name: p.Name, Description: p.Description, Sample: samples[p.Name], Required: p.Required, TextOnly: p.TextOnly || p.Link,
		})
	}
	if saved, ok := texts[mail.Key]; ok {
		t.UpdatedAt, t.UpdatedByName, t.UpdatedByEmail = saved.UpdatedAt, saved.UpdatedByName, saved.UpdatedByEmail
		if saved.Edited {
			t.Subject, t.Text, t.Edited = saved.Subject, saved.Text, true
			if err := mail.Check(saved.Subject, saved.Text); err != nil {
				t.Problem = new(err.Error())
			}
		}
	}
	return t
}

// Texts lists what every mail says.
func (s *Store) Texts(ctx context.Context) ([]Text, error) {
	saved, err := s.savedTexts(ctx, "")
	if err != nil {
		return nil, err
	}
	var list []Text
	for _, mail := range mailtexts.All() {
		list = append(list, s.text(mail, saved))
	}
	return list, nil
}

// checked returns the mail called key and in as it is stored, or the
// ValidationError that says what is wrong with it.
func checked(key string, in TextInput) (*mailtexts.Mail, TextInput, error) {
	mail := mailtexts.Find(key)
	if mail == nil {
		return nil, in, ErrNoText
	}
	in.Subject = strings.TrimSpace(in.Subject)
	in.Text = strings.TrimSpace(strings.ReplaceAll(in.Text, "\r\n", "\n"))
	return mail, in, mail.Check(in.Subject, in.Text)
}

// PreviewText writes the mail called key with made-up values and the text in,
// which is not saved. It refuses what PutText refuses.
func (s *Store) PreviewText(key string, in TextInput) (Preview, error) {
	mail, in, err := checked(key, in)
	if err != nil {
		return Preview{}, err
	}
	subject, text := mail.Fill(in.Subject, in.Text, mail.Samples(s.cfg.AdminURL))
	return Preview{Key: key, Name: mail.Name, Subject: subject, Text: text}, nil
}

// PutText saves the text of the mail called key. It returns ErrNoText for an
// unknown key, a mailtexts.ValidationError for a text that cannot be sent, and
// ErrStaleText when the text read at in.UpdatedAt is no longer the one in use.
func (s *Store) PutText(ctx context.Context, key string, in TextInput, actor *auth.User) (Text, error) {
	mail, in, err := checked(key, in)
	if err != nil {
		return Text{}, err
	}
	saved := savedText{Key: key, Subject: in.Subject, Text: in.Text, Edited: true}
	saved.UpdatedByName, saved.UpdatedByEmail = authorNames(actor)
	// The condition is part of each write, so of two saves made against the same
	// read only one passes.
	args := []any{key, in.Subject, in.Text, authorID(actor)}
	write := `INSERT INTO email_texts (key, subject, text, edited, updated_by) VALUES ($1, $2, $3, true, $4)
		ON CONFLICT (key) DO UPDATE SET subject = EXCLUDED.subject, text = EXCLUDED.text, edited = true, updated_at = now(), updated_by = EXCLUDED.updated_by
		RETURNING updated_at`
	if in.UpdatedAt != nil && in.UpdatedAt.Equal(never) {
		write = `INSERT INTO email_texts (key, subject, text, edited, updated_by) VALUES ($1, $2, $3, true, $4)
			ON CONFLICT (key) DO NOTHING RETURNING updated_at`
	} else if in.UpdatedAt != nil {
		write = `UPDATE email_texts SET subject = $2, text = $3, edited = true, updated_at = now(), updated_by = $4
			WHERE key = $1 AND updated_at = $5 RETURNING updated_at`
		args = append(args, *in.UpdatedAt)
	}
	err = s.pool.QueryRow(ctx, write, args...).Scan(&saved.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Text{}, ErrStaleText
	}
	if err != nil {
		return Text{}, fmt.Errorf("save mail text: %w", err)
	}
	return s.text(mail, map[string]savedText{key: saved}), nil
}

// RestoreText removes the edited text of the mail called key, which then goes out
// with the built-in one again. It returns ErrNoText for an unknown key, and
// ErrStaleText when the text read at readAt, which can be nil, is no longer the
// one in use.
func (s *Store) RestoreText(ctx context.Context, key string, readAt *time.Time, actor *auth.User) (Text, error) {
	mail := mailtexts.Find(key)
	if mail == nil {
		return Text{}, ErrNoText
	}
	var changedAt, currentAt *time.Time
	var wasEdited *bool
	var currentName, currentEmail *string
	err := s.pool.QueryRow(ctx, `
		WITH current AS (
			SELECT t.edited, t.updated_at, u.name, u.email FROM email_texts t
			LEFT JOIN users u ON u.id = t.updated_by WHERE t.key = $1
		), changed AS (
			UPDATE email_texts SET subject = '', text = '', edited = false, updated_at = now(), updated_by = $3
			WHERE key = $1 AND edited AND ($2::timestamptz IS NULL OR updated_at = $2)
			RETURNING updated_at
		)
		SELECT (SELECT updated_at FROM changed), (SELECT edited FROM current), (SELECT updated_at FROM current),
			(SELECT name FROM current), (SELECT email FROM current)`, key, readAt, authorID(actor)).
		Scan(&changedAt, &wasEdited, &currentAt, &currentName, &currentEmail)
	if err != nil {
		return Text{}, fmt.Errorf("restore mail text: %w", err)
	}
	if changedAt != nil {
		saved := savedText{Key: key, UpdatedAt: *changedAt}
		saved.UpdatedByName, saved.UpdatedByEmail = authorNames(actor)
		return s.text(mail, map[string]savedText{key: saved}), nil
	}
	stale := false
	if wasEdited == nil {
		stale = readAt != nil && !readAt.Equal(never)
	} else if readAt != nil && (currentAt == nil || !readAt.Equal(*currentAt)) {
		stale = *wasEdited || !readAt.Equal(never)
	}
	if stale {
		return Text{}, ErrStaleText
	}
	if currentAt != nil {
		return s.text(mail, map[string]savedText{key: {Key: key, UpdatedAt: *currentAt, UpdatedByName: currentName, UpdatedByEmail: currentEmail}}), nil
	}
	return s.text(mail, nil), nil
}
