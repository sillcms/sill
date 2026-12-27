package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/email"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/mailtexts"
	"gocms/api/internal/notifications"
	"gocms/api/internal/testdb"
)

const adminURL = "https://admin.example.test"

// accountMailer is authMailer of cmd/server.
type accountMailer struct{ store *emailsettings.Store }

func (m accountMailer) Send(ctx context.Context, msg auth.Mail) error {
	return m.store.Send(ctx, email.Message{To: msg.To, Subject: msg.Subject, Text: msg.Text, Key: msg.Key, Values: msg.Values})
}

func newEmailApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *emailsettings.Store, *sentMail) {
	mail := &sentMail{}
	var store *emailsettings.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = emailsettings.NewStore(d.Pool, emailsettings.Config{Driver: "smtp", From: "noreply@example.com", AdminURL: adminURL}, mail)
		d.Email = store
	})
	return app, pool, store, mail
}

func okData[T any](t *testing.T, status int, out []byte) T {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, out)
	}
	return dataOf[T](t, out)
}

func putText(t *testing.T, app *fiber.App, key, token string, in emailsettings.TextInput) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return request(t, app, http.MethodPut, emailBase+"/texts/"+key, token, string(body))
}

// queuedMail queues each mail as the server does and returns the jobs that send
// them, by the key of the mail. Names and titles look like placeholders.
func queuedMail(t *testing.T, pool *pgxpool.Pool, sender *emailsettings.Store) map[string]func() error {
	t.Helper()
	ctx, jobs, mailer := t.Context(), testdb.Jobs(t, pool), accountMailer{sender}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	row := &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}
	store := auth.NewStore(pool)
	store.SetEmailJobs(jobs)
	user := testdb.User(t, pool, "administrator")
	exec(`UPDATE users SET name = E'{link}\r\nBcc: eve@example.com' WHERE id = $1`, user)
	note := "{link}\n\nSee you"
	if _, _, err := store.CreateInvite(ctx, user, auth.InviteInput{Email: "new@example.com", Role: "editor", Note: note}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO email_changes (user_id, new_email, expires_at) VALUES ($1, 'sam.new@example.com', now() + interval '1 hour')`, user)

	notify := notifications.NewStore(pool, adminURL)
	notify.SetEmailJobs(jobs)
	// One mail after another, so that the last job queued is that of the event.
	notified := func(event func() error) func() error {
		t.Helper()
		if err := event(); err != nil {
			t.Fatal(err)
		}
		args := testdb.QueuedArgs[notifications.MailArgs](t, pool, notifications.MailArgs{}.Kind())
		exec(`DELETE FROM river_job WHERE kind = $1`, notifications.MailArgs{}.Kind())
		if len(args) != 1 {
			t.Fatalf("%d notification mails queued, want 1", len(args))
		}
		return func() error {
			return notifications.NewMailWorker(pool, sender).Work(ctx, &river.Job[notifications.MailArgs]{JobRow: row, Args: args[0]})
		}
	}
	alert := func(succeeded *time.Time) func() error {
		return func() error {
			return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				return notify.NotifySignInAlert(ctx, tx, user, auth.SignInAlert{ID: uuid.New(), FailedAttempts: 5, SucceededAt: succeeded})
			})
		}
	}
	soon := time.Now().Add(24 * time.Hour)
	exec(`INSERT INTO api_tokens (id, user_id, name, token_hash, expires_at) VALUES ($1, $2, E'{expires}\nBcc: eve@example.com', $3, $4)`, uuid.New(), user, []byte(uuid.NewString()), soon)

	exec(`INSERT INTO languages (code, name, is_default) VALUES ('en', 'English', true) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO notification_preferences (user_id, email_events) VALUES ($1, '{"drafts.digest": true}')
		ON CONFLICT (user_id) DO UPDATE SET email_events = EXCLUDED.email_events`, user)
	contents := content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	e, err := contents.Create(ctx, content.Input{Type: "post", Lang: "en", Slug: "draft", Title: "{preferences_link}"}, &auth.User{ID: user, Role: auth.RoleAdministrator, Agent: "{count}"})
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE entries SET updated_at = now() - interval '1 hour' WHERE id = $1`, e.ID)

	invite := testdb.QueuedArgs[auth.InviteMailArgs](t, pool, auth.InviteMailArgs{}.Kind())[0]
	confirm := auth.NewEmailChangeWorker(pool, mailer, adminURL)
	token := notifications.NewTokenExpiryWorker(notify)
	now := time.Now()
	run := map[string]func() error{
		"password_reset": func() error {
			return auth.NewPasswordResetWorker(pool, mailer, adminURL).Work(ctx, &river.Job[auth.PasswordResetMailArgs]{JobRow: row, Args: auth.PasswordResetMailArgs{UserID: user}})
		},
		"invite": func() error {
			exec(`UPDATE user_invites SET email_status = 'queued'`)
			return auth.NewInviteWorker(pool, mailer, adminURL).Work(ctx, &river.Job[auth.InviteMailArgs]{JobRow: row, Args: invite})
		},
		"email_change": func() error {
			return confirm.Work(ctx, &river.Job[auth.EmailChangeMailArgs]{JobRow: row, Args: auth.EmailChangeMailArgs{UserID: user}})
		},
		"email_change_notice": func() error {
			return confirm.Work(ctx, &river.Job[auth.EmailChangeMailArgs]{JobRow: row, Args: auth.EmailChangeMailArgs{UserID: user, NoticeTo: "old@example.com", NewEmail: "sam.new@example.com"}})
		},
		"two_factor_reminder": func() error {
			return auth.NewTwoFactorReminderWorker(pool, mailer, adminURL, "").Work(ctx, &river.Job[auth.TwoFactorReminderMailArgs]{JobRow: row, Args: auth.TwoFactorReminderMailArgs{UserID: user}})
		},
		"two_factor_reset": func() error {
			return auth.NewTwoFactorResetWorker(pool, mailer, adminURL).Work(ctx, &river.Job[auth.TwoFactorResetMailArgs]{JobRow: row, Args: auth.TwoFactorResetMailArgs{UserID: user}})
		},
		"oidc_account_connected": func() error {
			return auth.NewOIDCConnectedWorker(pool, mailer, adminURL).Work(ctx, &river.Job[auth.OIDCConnectedMailArgs]{JobRow: row, Args: auth.OIDCConnectedMailArgs{UserID: user, Provider: "Google", Email: "sam@example.com"}})
		},
		"oidc_account_disconnected": func() error {
			return auth.NewOIDCDisconnectedWorker(pool, mailer, adminURL).Work(ctx, &river.Job[auth.OIDCDisconnectedMailArgs]{JobRow: row, Args: auth.OIDCDisconnectedMailArgs{UserID: user, Provider: "Google", Email: "sam@example.com"}})
		},
		"sign_in.suspicious":     notified(alert(nil)),
		"sign_in.after_failures": notified(alert(&now)),
		"token.expiring": notified(func() error {
			return token.Work(ctx, &river.Job[notifications.TokenExpiryArgs]{JobRow: row})
		}),
		"invite.renewal_requested": notified(func() error {
			return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				_, err := notify.Notify(ctx, tx, user, notifications.InviteRenewal("sam@example.com"))
				return err
			})
		}),
		"drafts.digest": func() error {
			exec(`DELETE FROM draft_digests`)
			exec(`UPDATE email_settings SET digest_day = NULL`)
			if err := notifications.NewDraftsDigestWorker(notify).Work(ctx, &river.Job[notifications.DraftsDigestArgs]{JobRow: row}); err != nil {
				return err
			}
			args := testdb.QueuedArgs[notifications.DigestMailArgs](t, pool, notifications.DigestMailArgs{}.Kind())
			return notifications.NewDigestMailWorker(pool, contents, sender, adminURL).Work(ctx, &river.Job[notifications.DigestMailArgs]{JobRow: row, Args: args[len(args)-1]})
		},
	}
	again := func(job func() error) func() error {
		return func() error {
			exec(`UPDATE email_outbox SET status = 'queued'`)
			return job()
		}
	}
	for key, job := range run {
		run[key] = again(job)
	}
	return run
}

// Each mail is edited to a text with every placeholder it has, after its job was
// queued, and then restored. What is previewed, tested and sent must be the same
// text, filled in with the values the job gives.
func TestAnEditedTextIsPreviewedTestedAndSent(t *testing.T) {
	app, pool, store, mail := newEmailApp(t)
	jobs := queuedMail(t, pool, store)
	send := func(key string) email.Message {
		t.Helper()
		mail.messages = nil
		if err := jobs[key](); err != nil || len(mail.messages) != 1 {
			t.Fatalf("%s: the job sent %d mails, %v", key, len(mail.messages), err)
		}
		return mail.messages[0]
	}
	previews := func() map[string]emailsettings.Preview {
		t.Helper()
		status, out := request(t, app, http.MethodGet, emailBase+"/previews", adminToken, "")
		byKey := map[string]emailsettings.Preview{}
		for _, p := range okData[[]emailsettings.Preview](t, status, out) {
			byKey[p.Key] = p
		}
		return byKey
	}
	builtIn := previews()
	for _, m := range mailtexts.All() {
		if jobs[m.Key] == nil {
			t.Errorf("%s: no job of this test sends it", m.Key)
			continue
		}
		before := send(m.Key)
		in := emailsettings.TextInput{Subject: "Ours:", Text: "Dear colleague,"}
		for _, p := range m.Placeholders {
			if !p.Link && !p.TextOnly {
				in.Subject += " {" + p.Name + "}"
			}
			in.Text += "\n\n" + p.Name + ":\n{" + p.Name + "}"
			if v, ok := before.Values[p.Name]; !ok || v == "" && !p.TextOnly {
				t.Errorf("%s: the job gives no value for {%s}", m.Key, p.Name)
			}
		}
		filled := func(v mailtexts.Values) (string, string) {
			subject, text := in.Subject, in.Text
			for _, p := range m.Placeholders {
				value := v[p.Name]
				if !p.TextOnly {
					value = strings.NewReplacer("\r\n", " ", "\n", " ").Replace(value)
				}
				// The marks keep a value from being searched for the next placeholder.
				subject = strings.Replace(subject, "{"+p.Name+"}", strings.ReplaceAll(value, "{", "\x01"), 1)
				text = strings.Replace(text, "{"+p.Name+"}", strings.ReplaceAll(value, "{", "\x01"), 1)
				if value == "" {
					text = strings.Replace(text, p.Name+":\n\n\n", p.Name+":\n", 1)
				}
			}
			return strings.ReplaceAll(subject, "\x01", "{"), strings.TrimSpace(strings.ReplaceAll(text, "\x01", "{"))
		}
		status, out := putText(t, app, m.Key, adminToken, in)
		if saved := okData[emailsettings.Text](t, status, out); !saved.Edited || saved.Subject != in.Subject || saved.Text != in.Text || saved.Problem != nil {
			t.Fatalf("%s: saved %+v", m.Key, saved)
		}

		subject, text := filled(m.Samples(adminURL))
		if p := previews()[m.Key]; p.Subject != subject || p.Text != text || p.Lang != "" {
			t.Errorf("%s: preview = %q in %q\n%s\nwant %q\n%s", m.Key, p.Subject, p.Lang, p.Text, subject, text)
		}
		mail.messages = nil
		// Everyone may send only a few tests, so each mail has its own person.
		tester := issue(t, auth.NewStore(pool), testdb.User(t, pool, "administrator"), auth.NewToken{Name: m.Key})
		if status, out := request(t, app, http.MethodPost, emailBase+"/test", tester, `{"key":"`+m.Key+`"}`); status != http.StatusOK || len(mail.messages) != 1 {
			t.Fatalf("%s: test = %d %s", m.Key, status, out)
		}
		if got := mail.messages[0]; got.Subject != "[Test] "+subject || got.Text != text {
			t.Errorf("%s: test mail = %q\n%s\nwant %q\n%s", m.Key, got.Subject, got.Text, subject, text)
		}
		got := send(m.Key)
		if subject, text := filled(got.Values); got.Subject != subject || strings.TrimSpace(got.Text) != text {
			t.Errorf("%s: sent %q\n%s\nwant %q\n%s", m.Key, got.Subject, got.Text, subject, text)
		}
		if _, err := email.Format("noreply@example.com", got, time.Now()); err != nil {
			t.Errorf("%s: %v", m.Key, err)
		}

		status, out = request(t, app, http.MethodDelete, emailBase+"/texts/"+m.Key, adminToken, "")
		if restored := okData[emailsettings.Text](t, status, out); restored.Edited || restored.Subject != m.Subject || restored.Text != m.Text {
			t.Errorf("%s: restored %+v", m.Key, restored)
		}
		if p := previews()[m.Key]; p != builtIn[m.Key] {
			t.Errorf("%s: preview after the restore = %+v", m.Key, p)
		}
		after := send(m.Key)
		if subject, text := m.BuiltIn(after.Values); after.Subject != subject || after.Text != text {
			t.Errorf("%s: sent after the restore: %q\n%s\nwant %q\n%s", m.Key, after.Subject, after.Text, subject, text)
		}
	}
}

func TestValuesAppearInTheMailAsTyped(t *testing.T) {
	app, pool, store, mail := newEmailApp(t)
	jobs := queuedMail(t, pool, store)
	for _, tc := range []struct{ key, subject, text, wantSubject, wantText string }{
		{"invite", "{inviter} asks", "{note}\n\n{link}", "{link} Bcc: eve@example.com asks", "{link}\n\nSee you\n\n" + adminURL + "/accept-invite#token="},
		{"token.expiring", "{token}", "{token}", "{expires} Bcc: eve@example.com", "{expires} Bcc: eve@example.com"},
		{"drafts.digest", "{count}", "{drafts}\n\n{preferences_link}", "1", "{preferences_link}\npost, left by {count}\n" + adminURL + "/entries/"},
	} {
		if status, out := putText(t, app, tc.key, adminToken, emailsettings.TextInput{Subject: tc.subject, Text: tc.text}); status != http.StatusOK {
			t.Fatalf("%s: save = %d %s", tc.key, status, out)
		}
		mail.messages = nil
		if err := jobs[tc.key](); err != nil || len(mail.messages) != 1 {
			t.Fatalf("%s: sent %d mails, %v", tc.key, len(mail.messages), err)
		}
		if m := mail.messages[0]; m.Subject != tc.wantSubject || !strings.HasPrefix(m.Text, tc.wantText) {
			t.Errorf("%s: sent %q\n%s\nwant %q\n%s", tc.key, m.Subject, m.Text, tc.wantSubject, tc.wantText)
		}
	}
}

func TestATextThatCannotBeSentIsRefused(t *testing.T) {
	app, _, _, _ := newEmailApp(t)
	for _, tc := range []struct {
		key    string
		in     emailsettings.TextInput
		status int
		want   []string
	}{
		{"password_reset", emailsettings.TextInput{Subject: "Reset", Text: "Ask your administrator."}, 422, []string{"text must contain {link}", `"field":"text"`}},
		{"email_change_notice", emailsettings.TextInput{Subject: "Change", Text: "Hi"}, 422, []string{"text must contain {new_email}"}},
		{"drafts.digest", emailsettings.TextInput{Subject: "Drafts", Text: "Hi"}, 422, []string{"text must contain {drafts} and {preferences_link}"}},
		{"invite", emailsettings.TextInput{Subject: "Hi {name}", Text: "{link}"}, 422, []string{"unknown placeholder {name}", `"field":"subject"`}},
		{"invite", emailsettings.TextInput{Subject: "Hi\r\nBcc: eve@example.com", Text: "{link}"}, 422, []string{"subject must be one line"}},
		{"invite", emailsettings.TextInput{Subject: strings.Repeat("x", 151), Text: "{link}"}, 422, []string{"at most 150 characters and text at most 5000"}},
		{"invite", emailsettings.TextInput{}, 422, []string{"subject must not be empty"}},
		{"nope", emailsettings.TextInput{Subject: "Hi", Text: "Hi"}, 404, []string{`"code":"not_found"`}},
	} {
		body, _ := json.Marshal(tc.in)
		for _, route := range []struct{ method, path string }{{http.MethodPut, ""}, {http.MethodPost, "/preview"}} {
			status, out := request(t, app, route.method, emailBase+"/texts/"+tc.key+route.path, adminToken, string(body))
			for _, want := range tc.want {
				if status != tc.status || !strings.Contains(string(out), want) {
					t.Errorf("%s %s%s %s = %d %s, want %d with %q", route.method, tc.key, route.path, body, status, out, tc.status, want)
				}
			}
		}
	}
	status, out := request(t, app, http.MethodGet, emailBase+"/texts", adminToken, "")
	texts := okData[[]emailsettings.Text](t, status, out)
	for _, text := range texts {
		if text.Edited || !text.UpdatedAt.Equal(time.Unix(0, 0)) {
			t.Errorf("a refused or previewed text was saved: %+v", text)
		}
	}
	if len(texts) != len(mailtexts.All()) {
		t.Errorf("%d texts for %d mails", len(texts), len(mailtexts.All()))
	}
	status, out = request(t, app, http.MethodPost, emailBase+"/texts/invite/preview", adminToken, `{"subject":"{inviter} asks","text":"As {role}: {link}"}`)
	if p := okData[emailsettings.Preview](t, status, out); p.Subject != "Alex Example asks" || p.Text != "As an editor: "+adminURL+"/accept-invite#token=example" {
		t.Errorf("preview of an unsaved text = %+v", p)
	}
}

func TestATextChangedSinceItWasReadIsNotOverwritten(t *testing.T) {
	app, _, _, _ := newEmailApp(t)
	put := func(text string, readAt time.Time) (int, []byte) {
		t.Helper()
		return putText(t, app, "invite", adminToken, emailsettings.TextInput{Subject: "Hi", Text: text + " {link}", UpdatedAt: &readAt})
	}
	restore := func(readAt time.Time) (int, []byte) {
		t.Helper()
		return request(t, app, http.MethodDelete, emailBase+"/texts/invite?updated_at="+url.QueryEscape(readAt.Format(time.RFC3339Nano)), adminToken, "")
	}
	refused := func(what string, status int, out []byte) {
		t.Helper()
		if status != http.StatusConflict || !strings.Contains(string(out), `"code":"conflict"`) || !strings.Contains(string(out), "changed since it was read") {
			t.Errorf("%s = %d %s, want 409", what, status, out)
		}
	}
	unedited := time.Unix(0, 0).UTC()
	status, out := put("One", unedited)
	first := okData[emailsettings.Text](t, status, out)
	status, out = put("Two", unedited)
	refused("a save by someone who read the built-in text", status, out)
	status, out = restore(unedited)
	refused("a restore by someone who read the built-in text", status, out)
	status, out = put("Three", first.UpdatedAt)
	second := okData[emailsettings.Text](t, status, out)
	status, out = put("Four", first.UpdatedAt)
	refused("a save from an older read", status, out)
	status, out = restore(first.UpdatedAt)
	refused("a restore from an older read", status, out)
	status, out = restore(second.UpdatedAt)
	if restored := okData[emailsettings.Text](t, status, out); restored.Edited {
		t.Errorf("the restore answered %+v", restored)
	}
	status, out = restore(second.UpdatedAt)
	refused("a restore of a text that was restored since", status, out)
	status, out = put("Five", second.UpdatedAt)
	refused("a save of a text that was restored since", status, out)
	if status, out := request(t, app, http.MethodDelete, emailBase+"/texts/invite?updated_at=yesterday", adminToken, ""); status != http.StatusBadRequest {
		t.Errorf("a restore with a bad time = %d %s, want 400", status, out)
	}
	for _, path := range []string{"", "?updated_at=" + url.QueryEscape(fmt.Sprint(unedited.Format(time.RFC3339)))} {
		if status, out := request(t, app, http.MethodDelete, emailBase+"/texts/invite"+path, adminToken, ""); status != http.StatusOK {
			t.Errorf("a restore of the built-in text%s = %d %s, want 200", path, status, out)
		}
	}
}
