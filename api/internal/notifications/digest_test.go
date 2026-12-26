package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/email"
	"gocms/api/internal/testdb"
)

func TestDigestDay(t *testing.T) {
	zone := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	berlin, auckland, la := zone("Europe/Berlin"), zone("Pacific/Auckland"), zone("America/Los_Angeles")
	for _, tc := range []struct {
		name string
		now  time.Time
		loc  *time.Location
		want string
	}{
		{"just before the hour", time.Date(2026, 12, 10, 7, 59, 59, 0, berlin), berlin, "2026-12-09"},
		{"at the hour", time.Date(2026, 12, 10, 8, 0, 0, 0, berlin), berlin, "2026-12-10"},
		// Berlin's clocks go forward on 28 March 2027 and back on 31 October 2027.
		{"winter, 06:59 UTC", time.Date(2027, 3, 27, 6, 59, 0, 0, time.UTC), berlin, "2027-03-26"},
		{"summer time began, 06:00 UTC", time.Date(2027, 3, 28, 6, 0, 0, 0, time.UTC), berlin, "2027-03-28"},
		{"summer time ended, 06:30 UTC", time.Date(2027, 10, 31, 6, 30, 0, 0, time.UTC), berlin, "2027-10-30"},
		{"summer time ended, 07:00 UTC", time.Date(2027, 10, 31, 7, 0, 0, 0, time.UTC), berlin, "2027-10-31"},
		{"a day ahead of UTC", time.Date(2026, 12, 31, 19, 0, 0, 0, time.UTC), auckland, "2027-01-01"},
		{"a day behind UTC", time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC), la, "2026-12-31"},
	} {
		if got := digestDay(tc.now, tc.loc).Format(time.DateOnly); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestPlainLine(t *testing.T) {
	for in, want := range map[string]string{
		"Release 2.0 at 10:30, e.g. today...":                      "Release 2.0 at 10:30, e. g. today...",
		"Wait... what? Yes: now":                                   "Wait... what? Yes: now",
		"Two\r\nlines\u2028and\u2029more\x00":                      "Two lines and more",
		"tab\tand \u202egnp.exe\u202c":                             "tab and gnp. exe",
		"zero\u200bwidth\ufeff":                                    "zerowidth",
		"https://evil.example/reset":                               "https: //evil. example/reset",
		"WWW.EVIL.EXAMPLE":                                         "WWW. EVIL. EXAMPLE",
		"evil.\u200dexample":                                       "evil. \u200dexample",
		"evil.\ufe0fexample evil.\u034fexample evil.\u0903example": "evil. \ufe0fexample evil. \u034fexample evil. \u0903example",
		"evil.\U000e0fffexample https:\ufe0f//evil":                "evil. \U000e0fffexample https: \ufe0f//evil",
		"evil﹒example":                                             "evil﹒ example",
		"evil。example evil．example":                                "evil。 example evil． example",
		"mailto:help@evil.example":                                 "mailto: help@ evil. example",
		"file:\\\\host\\share \\\\host\\x":                         "file: \\ \\host\\share \\ \\host\\x",
		"\\\\host\\share":                                          "\\ \\host\\share",
		"http://192.0.2.1/x":                                       "http: //192. 0. 2. 1/x",
		"Go to evil.example.":                                      "Go to evil. example.",
		"نامه\u200cها 👩\u200d💻":                                    "نامه\u200cها 👩\u200d💻",
		"  ":                                                       "",
	} {
		if got := plainLine(in, 100); got != want {
			t.Errorf("plainLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := plainLine(strings.Repeat("ä", 200), 100); got != strings.Repeat("ä", 99)+"…" {
		t.Errorf("a long line became %q", got)
	}
}

// digestSite is a site at a time it sets, with people who want the digest.
type digestSite struct {
	*testing.T
	pool   *pgxpool.Pool
	store  *Store
	mailer *recordingMailer
	now    time.Time
	writer auth.User
}

func newDigestSite(t *testing.T) *digestSite {
	pool := testdb.Open(t)
	s := &digestSite{T: t, pool: pool, store: NewStore(pool, "https://admin.example.test"), mailer: &recordingMailer{},
		now: time.Date(2026, 12, 10, 8, 2, 0, 0, time.UTC)}
	s.store.SetEmailJobs(testdb.Jobs(t, pool))
	s.exec(`INSERT INTO languages (code, name, is_default) VALUES ('en', 'English', true) ON CONFLICT DO NOTHING`)
	s.writer = s.person(auth.RoleAuthor, false)
	return s
}

func (s *digestSite) exec(sql string, args ...any) {
	s.Helper()
	if _, err := s.pool.Exec(s.Context(), sql, args...); err != nil {
		s.Fatalf("%s: %v", sql, err)
	}
}

func (s *digestSite) person(role auth.Role, wants bool) auth.User {
	s.Helper()
	u, err := auth.NewStore(s.pool).CreateUser(s.Context(), uuid.NewString()+"@example.test", "Person", role)
	if err != nil {
		s.Fatal(err)
	}
	if wants {
		s.prefer(u, `{"events":{"drafts.digest":true}}`)
	}
	return u
}

func (s *digestSite) prefer(u auth.User, body string) {
	s.Helper()
	p, err := DecodePreferences(strings.NewReader(body))
	if err != nil {
		s.Fatal(err)
	}
	if _, err := s.store.PutPreferences(s.Context(), u.ID, p); err != nil {
		s.Fatal(err)
	}
}

// draft adds a draft of author, last saved through agent at a time.
func (s *digestSite) draft(author auth.User, title, agent string, at time.Time) uuid.UUID {
	s.Helper()
	author.Agent = agent
	store := content.NewStore(s.pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	e, err := store.Create(s.Context(), content.Input{Type: "post", Lang: "en", Slug: uuid.NewString(), Title: title}, &author)
	if err != nil {
		s.Fatalf("create draft: %v", err)
	}
	s.exec(`UPDATE entries SET updated_at = $2 WHERE id = $1`, e.ID, at)
	return e.ID
}

// queue runs the periodic job and returns the mail jobs that wait now.
func (s *digestSite) queue() []DigestMailArgs {
	s.Helper()
	w := NewDraftsDigestWorker(s.store)
	w.now = func() time.Time { return s.now }
	if err := w.Work(s.Context(), &river.Job[DraftsDigestArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
		s.Fatalf("queue digests: %v", err)
	}
	return testdb.QueuedArgs[DigestMailArgs](s.T, s.pool, DigestMailArgs{}.Kind())
}

func (s *digestSite) work(args DigestMailArgs, attempt int) error {
	s.Helper()
	return s.workWith(s.mailer, args, attempt)
}

func (s *digestSite) workWith(mailer Mailer, args DigestMailArgs, attempt int) error {
	s.Helper()
	w := NewDigestMailWorker(s.pool, content.NewStore(s.pool, deploy.NotifierFunc(deploy.RecordTagsTx)), mailer, "https://admin.example.test")
	w.now = func(context.Context, pgx.Tx) (time.Time, error) { return s.now, nil }
	return w.Work(s.Context(), &river.Job[DigestMailArgs]{JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 10}, Args: args})
}

// day queues the digests, works each job as River does and returns the mails.
func (s *digestSite) day() []email.Message {
	s.Helper()
	s.mailer.sent = nil
	for _, args := range s.queue() {
		if err := s.work(args, 1); err != nil {
			s.Fatalf("send digest: %v", err)
		}
	}
	s.exec(`DELETE FROM river_job`)
	return s.mailer.sent
}

func (s *digestSite) state(u auth.User) string {
	s.Helper()
	var state string
	if err := s.pool.QueryRow(s.Context(), `SELECT status FROM draft_digests WHERE user_id = $1`, u.ID).Scan(&state); err != nil {
		s.Fatal(err)
	}
	return state
}

func TestDigestListsOnlyWhatAPersonMaySee(t *testing.T) {
	s := newDigestSite(t)
	editor, author := s.person(auth.RoleEditor, true), s.person(auth.RoleAuthor, true)
	s.person(auth.RoleEditor, false) // never asked for it
	early := s.now.Add(-time.Hour)
	own := s.draft(author, "Own draft", "Bot", early)
	other := s.draft(s.writer, "Someone else's draft", "Claude", early.Add(-time.Hour))
	s.draft(s.writer, "Written by hand", "", early)
	approved := s.draft(s.writer, "Approved already", "Claude", early)
	s.exec(`INSERT INTO entry_reviews (entry_id, state, approved_version, approved_terms_version, decided_at)
		SELECT id, 'approved', version, terms_version, $2 FROM entries WHERE id = $1`, approved, s.now)
	sentBack := s.draft(s.writer, "Sent back", "Claude", early)
	s.exec(`INSERT INTO entry_reviews (entry_id, state, decided_at) VALUES ($1, 'changes_requested', $2)`, sentBack, s.now)
	redone := s.draft(s.writer, "Sent back and changed since", "Claude", early.Add(-2*time.Hour))
	s.exec(`INSERT INTO entry_reviews (entry_id, state, decided_at) VALUES ($1, 'changes_requested', $2)`, redone, early.Add(-3*time.Hour))
	s.exec(`UPDATE entries SET status = 'trash' WHERE id = $1`, s.draft(s.writer, "Trashed", "Claude", early))

	mails := map[string]email.Message{}
	for _, m := range s.day() {
		mails[m.To] = m
	}
	if len(mails) != 2 {
		t.Fatalf("%d people got a mail, want the 2 who asked for it", len(mails))
	}
	link := func(id uuid.UUID) string { return "https://admin.example.test/entries/" + id.String() }
	wantEditor := "Agents left 3 drafts that wait for review.\n\n" +
		"Own draft\npost, left by Bot\n" + link(own) + "\n\n" +
		"Someone else's draft\npost, left by Claude\n" + link(other) + "\n\n" +
		"Sent back and changed since\npost, left by Claude\n" + link(redone) + "\n\n" +
		"You get this mail because you turned it on. To stop it, change your email preferences:\nhttps://admin.example.test/notifications?view=preferences"
	if m := mails[editor.Email]; m.Subject != "3 drafts from agents wait for review" || m.Text != wantEditor {
		t.Errorf("the editor got %q\n%s\nwant\n%s", m.Subject, m.Text, wantEditor)
	}
	if m := mails[author.Email]; m.Subject != "1 draft from an agent waits for review" || strings.Contains(m.Text, "Someone else") || !strings.Contains(m.Text, link(own)) {
		t.Errorf("the author got %q\n%s\nwant their own draft alone", m.Subject, m.Text)
	}
}

func TestDigestFollowsACustomRole(t *testing.T) {
	s := newDigestSite(t)
	role, err := auth.NewStore(s.pool).CreateRole(t.Context(), &auth.User{Role: auth.RoleAdministrator},
		auth.RoleInput{Label: "Desk", Capabilities: []auth.Capability{auth.CapEntriesEditOwn, auth.CapEntriesEditAny}}, "")
	if err != nil {
		t.Fatal(err)
	}
	reader := s.person(role.Key, true)
	s.draft(s.writer, "Someone else's draft", "Claude", s.now.Add(-time.Hour))
	if mails := s.day(); len(mails) != 1 || mails[0].To != reader.Email || !strings.Contains(mails[0].Text, "Someone else's draft") {
		t.Errorf("mails = %+v, want one with the draft that this role may edit", mails)
	}
}

func TestDigestGoesOutOnceADay(t *testing.T) {
	s := newDigestSite(t)
	late := s.now
	s.now = late.Add(-3 * time.Minute)
	s.exec(`INSERT INTO email_settings (id, digest_day) VALUES (true, '2026-12-09')`)
	editor := s.person(auth.RoleEditor, true)
	s.draft(s.writer, "First", "Claude", late.Add(-time.Hour))
	if jobs := s.queue(); len(jobs) != 0 {
		t.Fatalf("queued %v at 07:59", jobs)
	}
	s.now = late
	jobs := s.queue()
	if len(jobs) != 1 || jobs[0] != (DigestMailArgs{UserID: editor.ID, Day: "2026-12-10"}) {
		t.Fatalf("queued %v, want one for the editor", jobs)
	}
	// The same job again, as after a crash of River, and the periodic one again.
	for range 2 {
		if err := s.work(jobs[0], 1); err != nil {
			t.Fatal(err)
		}
		if again := s.queue(); len(again) != 1 {
			t.Fatalf("queued %d mails for one day", len(again))
		}
	}
	if len(s.mailer.sent) != 1 {
		t.Fatalf("sent %d mails for one day, want 1", len(s.mailer.sent))
	}
	s.exec(`DELETE FROM river_job`)

	// Left after the mail: it has to wait for the next day.
	s.now = late.Add(3 * time.Hour)
	s.draft(s.writer, "Second", "Claude", late.Add(2*time.Hour))
	if mails := s.day(); len(mails) != 0 {
		t.Fatalf("a second mail on the same day: %+v", mails)
	}
	s.now = late.Add(24 * time.Hour)
	mails := s.day()
	if len(mails) != 1 || strings.Contains(mails[0].Text, "First") || !strings.Contains(mails[0].Text, "Second") {
		t.Fatalf("the next day = %+v, want the draft left since the last mail", mails)
	}
	s.now = late.Add(48 * time.Hour)
	if mails := s.day(); len(mails) != 0 || s.state(editor) != "skipped" {
		t.Fatalf("a day without drafts = %+v, %s", mails, s.state(editor))
	}
	// Down for three days: one mail when the server is back.
	s.draft(s.writer, "Third", "Claude", late.Add(50*time.Hour))
	s.now = late.Add(5*24*time.Hour + 6*time.Hour)
	if mails := s.day(); len(mails) != 1 {
		t.Fatalf("after three days without a server %d mails, want 1", len(mails))
	}
	if mails := s.day(); len(mails) != 0 {
		t.Fatalf("then %d more", len(mails))
	}
}

// Two servers look at the hour at the same moment, and River can work one job on
// both after a rescue.
func TestTwoServersSendOneDigest(t *testing.T) {
	s := newDigestSite(t)
	s.person(auth.RoleEditor, true)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	atOnce := func(work func() error) {
		t.Helper()
		start, errs := make(chan struct{}), make(chan error, 8)
		for range cap(errs) {
			go func() { <-start; errs <- work() }()
		}
		close(start)
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
	}
	tick := NewDraftsDigestWorker(s.store)
	tick.now = func() time.Time { return s.now }
	atOnce(func() error { return tick.Work(t.Context(), &river.Job[DraftsDigestArgs]{JobRow: &rivertype.JobRow{}}) })
	jobs := testdb.QueuedArgs[DigestMailArgs](t, s.pool, DigestMailArgs{}.Kind())
	if len(jobs) != 1 {
		t.Fatalf("%d mails queued, want 1", len(jobs))
	}
	mails := make(countingMailer, 8)
	send := NewDigestMailWorker(s.pool, content.NewStore(s.pool, deploy.NotifierFunc(deploy.RecordTagsTx)), mails, "https://admin.example.test")
	send.now = func(context.Context, pgx.Tx) (time.Time, error) { return s.now, nil }
	atOnce(func() error {
		return send.Work(t.Context(), &river.Job[DigestMailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}, Args: jobs[0]})
	})
	if len(mails) != 1 {
		t.Fatalf("%d mails sent, want 1", len(mails))
	}
}

// countingMailer has one element for each mail, and takes them at once.
type countingMailer chan struct{}

func (m countingMailer) Send(context.Context, email.Message) error {
	m <- struct{}{}
	return nil
}

// The database dates the saves, so a server whose clock is ahead of it must not
// count by its own.
func TestDigestCountsByTheClockOfTheDatabase(t *testing.T) {
	s := newDigestSite(t)
	s.person(auth.RoleEditor, true)
	s.exec(`CREATE SCHEMA slow_clock`)
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), `DROP SCHEMA slow_clock CASCADE`); err != nil {
			t.Error(err)
		}
	})
	for _, clock := range []string{"now", "statement_timestamp"} {
		s.exec(`CREATE FUNCTION slow_clock.` + clock + `() RETURNS timestamptz LANGUAGE sql AS $$SELECT pg_catalog.` + clock + `() - interval '5 minutes'$$`)
	}
	slow := testdb.OpenWithParam(t, s.pool, "search_path", "slow_clock,public,pg_catalog")
	var now time.Time
	if err := slow.QueryRow(t.Context(), `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	s.now = now
	s.draft(s.writer, "Before the mail", "Claude", now.Add(-time.Hour))
	job := s.queue()[0]
	w := NewDigestMailWorker(slow, content.NewStore(slow, deploy.NotifierFunc(deploy.RecordTagsTx)), s.mailer, "https://admin.example.test")
	if err := w.Work(t.Context(), &river.Job[DigestMailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}, Args: job}); err != nil {
		t.Fatal(err)
	}
	if len(s.mailer.sent) != 1 {
		t.Fatalf("%d mails, want 1", len(s.mailer.sent))
	}
	s.exec(`DELETE FROM river_job`)
	s.draft(s.writer, "Just after the mail", "Claude", now.Add(time.Second))
	s.now = s.now.Add(24 * time.Hour)
	mails := s.day()
	if len(mails) != 1 || !strings.Contains(mails[0].Text, "Just after") || strings.Contains(mails[0].Text, "Before") {
		t.Errorf("%d mails the next day, want 1 with the draft saved just after the mail: %+v", len(mails), mails)
	}
}

// A save has the time at which it began, also when it ends after the mail.
func TestDigestListsADraftWhoseSaveEndsAfterTheMail(t *testing.T) {
	s := newDigestSite(t)
	s.person(auth.RoleEditor, true)
	slow := s.draft(s.writer, "Saved slowly", "", s.now)
	save, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = save.Rollback(context.Background()) }()
	var began time.Time
	if err := save.QueryRow(t.Context(), `SELECT now()`).Scan(&began); err != nil {
		t.Fatal(err)
	}
	s.draft(s.writer, "Before the mail", "Claude", began.Add(-time.Hour))
	s.now = began.Add(5 * time.Minute)
	if mails := s.day(); len(mails) != 1 || strings.Contains(mails[0].Text, "Saved slowly") {
		t.Fatalf("while the save runs = %+v, want a mail without it", mails)
	}
	if _, err := save.Exec(t.Context(), `UPDATE entries SET updated_by_agent = 'Claude', updated_at = now() WHERE id = $1`, slow); err != nil {
		t.Fatal(err)
	}
	if err := save.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.now = s.now.Add(24 * time.Hour)
	mails := s.day()
	if len(mails) != 1 || !strings.Contains(mails[0].Text, "Saved slowly") || strings.Contains(mails[0].Text, "Before") {
		t.Errorf("%d mails the next day, want 1 with the draft whose save ended after the mail: %+v", len(mails), mails)
	}
}

// A mail that waited for the end of quiet hours can still be on its way when the
// next day is queued, and a second worker takes that one at once.
func TestDigestRemembersAMailThatEndsAfterTheNextDayBegan(t *testing.T) {
	s := newDigestSite(t)
	editor := s.person(auth.RoleEditor, true)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	first := s.queue()[0]
	var next DigestMailArgs
	var beside error
	if err := s.workWith(mailerFunc(func(ctx context.Context, m email.Message) error {
		s.exec(`UPDATE river_job SET state = 'running'`)
		s.now = s.now.Add(24 * time.Hour)
		next = s.queue()[0]
		beside = s.work(next, 1)
		return s.mailer.Send(ctx, m)
	}), first, 1); err != nil {
		t.Fatal(err)
	}
	var snooze *rivertype.JobSnoozeError
	if !errors.As(beside, &snooze) || len(s.mailer.sent) != 1 {
		t.Errorf("the next mail beside the one on its way = %v, %d mails, want a snooze and 1", beside, len(s.mailer.sent))
	}
	s.exec(`DELETE FROM river_job`)
	if err := s.work(next, 1); err != nil {
		t.Fatal(err)
	}
	if len(s.mailer.sent) != 1 || s.state(editor) != "skipped" {
		t.Errorf("%d mails with one draft, state %s, want 1 and skipped", len(s.mailer.sent), s.state(editor))
	}
}

type mailerFunc func(context.Context, email.Message) error

func (f mailerFunc) Send(ctx context.Context, m email.Message) error { return f(ctx, m) }

func TestTurningTheDigestOnWaitsForTheNextDay(t *testing.T) {
	s := newDigestSite(t)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	s.now = s.now.Add(4 * time.Hour)
	if jobs := s.queue(); len(jobs) != 0 {
		t.Fatal("nobody wants the digest, but one was queued")
	}
	s.person(auth.RoleEditor, true)
	if mails := s.day(); len(mails) != 0 {
		t.Fatalf("turned on at noon and mailed at once: %+v", mails)
	}
	s.now = s.now.Add(20 * time.Hour)
	if mails := s.day(); len(mails) != 1 {
		t.Fatalf("%d mails the next morning, want 1", len(mails))
	}
}

func TestDigestFollowsTheSiteTimeZone(t *testing.T) {
	s := newDigestSite(t)
	s.person(auth.RoleEditor, true)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-48*time.Hour))
	zone := func(name string) {
		s.exec(`INSERT INTO site_settings (id, timezone) VALUES (true, $1) ON CONFLICT (id) DO UPDATE SET timezone = EXCLUDED.timezone`, name)
	}
	zone("America/New_York")
	s.now = time.Date(2026, 12, 10, 12, 59, 0, 0, time.UTC)
	s.exec(`INSERT INTO email_settings (id, digest_day) VALUES (true, '2026-12-09')`)
	if mails := s.day(); len(mails) != 0 {
		t.Fatal("mailed at 07:59 in New York")
	}
	s.now = s.now.Add(time.Minute)
	if mails := s.day(); len(mails) != 1 {
		t.Fatalf("%d mails at 08:00 in New York, want 1", len(mails))
	}
	// It is still 10 December in Hawaii, before and after 08:00.
	zone("Pacific/Honolulu")
	s.draft(s.writer, "Later", "Claude", s.now.Add(time.Minute))
	for _, wait := range []time.Duration{time.Hour, 8 * time.Hour} {
		s.now = s.now.Add(wait)
		if mails := s.day(); len(mails) != 0 {
			t.Fatalf("a second mail for one day after the time zone changed: %+v", mails)
		}
	}
}

func TestDigestStopsForWhoeverMayNoLongerGetIt(t *testing.T) {
	for name, change := range map[string]func(*digestSite, auth.User){
		"account deactivated": func(s *digestSite, u auth.User) {
			if _, err := auth.NewStore(s.pool).DeactivateUser(s.Context(), u.ID); err != nil {
				s.Fatal(err)
			}
		},
		"role lowered": func(s *digestSite, u auth.User) {
			s.exec(`UPDATE users SET role = 'author' WHERE id = $1`, u.ID)
		},
		"turned off by the person": func(s *digestSite, u auth.User) { s.prefer(u, `{}`) },
		"person's email turned off": func(s *digestSite, u auth.User) {
			s.prefer(u, `{"email_enabled":false,"events":{"drafts.digest":true}}`)
		},
		"turned off for the site": func(s *digestSite, _ auth.User) {
			s.exec(`UPDATE email_settings SET events_off = '{drafts.digest}'`)
		},
		"draft reviewed": func(s *digestSite, _ auth.User) {
			s.exec(`UPDATE entries SET status = 'published', published_at = now()`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDigestSite(t)
			editor := s.person(auth.RoleEditor, true)
			s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
			jobs := s.queue()
			if len(jobs) != 1 {
				t.Fatalf("queued %d mails, want 1", len(jobs))
			}
			change(s, editor)
			if err := s.work(jobs[0], 1); err != nil {
				t.Fatal(err)
			}
			if len(s.mailer.sent) != 0 || s.state(editor) != "skipped" {
				t.Errorf("the queued mail was sent: %+v, state %s", s.mailer.sent, s.state(editor))
			}
			s.now = s.now.Add(24 * time.Hour)
			if mails := s.day(); len(mails) != 0 {
				t.Errorf("the next day it was sent: %+v", mails)
			}
		})
	}
}

// A change that ends while the worker looks at the person still counts.
func TestDigestSeesAChangeThatEndsBeforeItIsClaimed(t *testing.T) {
	const newAddress = "new-address@example.test"
	for name, tc := range map[string]struct{ change, to string }{
		"role lowered":              {`UPDATE users SET role = 'author' WHERE id = $1`, ""},
		"account deactivated":       {`UPDATE users SET deactivated_at = now() WHERE id = $1`, ""},
		"address changed":           {`UPDATE users SET email = '` + newAddress + `' WHERE id = $1`, newAddress},
		"turned off by the person":  {`UPDATE notification_preferences SET email_events = '{}' WHERE user_id = $1`, ""},
		"person's email turned off": {`UPDATE notification_preferences SET email_enabled = false WHERE user_id = $1`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDigestSite(t)
			editor := s.person(auth.RoleEditor, true)
			s.draft(s.writer, "Someone else's draft", "Claude", s.now.Add(-time.Hour))
			job := s.queue()[0]
			if err := testdb.ChangeDuring(t, s.pool, func() error { return s.work(job, 1) }, tc.change, editor.ID); err != nil {
				t.Fatal(err)
			}
			var to string
			if len(s.mailer.sent) > 0 {
				to = s.mailer.sent[0].To
			}
			if to != tc.to {
				t.Errorf("the mail went to %q, want %q", to, tc.to)
			}
		})
	}
}

// The claim can wait for its locks until quiet hours have begun.
func TestDigestReadsTheClockAfterItsLocks(t *testing.T) {
	s := newDigestSite(t)
	w := NewDigestMailWorker(s.pool, nil, nil, "")
	if err := pgx.BeginFunc(t.Context(), s.pool, func(tx pgx.Tx) error {
		var began time.Time
		if err := tx.QueryRow(t.Context(), `SELECT now() FROM pg_sleep(0.01)`).Scan(&began); err != nil {
			return err
		}
		now, err := w.now(t.Context(), tx)
		if waited := now.Sub(began); err == nil && waited < 10*time.Millisecond {
			t.Errorf("the clock reads %v after the transaction began, want at least 10ms", waited)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// Quiet hours that begin while the claim waits for the person's locks count:
// the clock has to be read after the wait, not before it.
func TestDigestReadsTheClockAfterWaitingForThePersonsLocks(t *testing.T) {
	s := newDigestSite(t)
	editor := s.person(auth.RoleEditor, false)
	s.prefer(editor, `{"events":{"drafts.digest":true},"quiet_hours":{"start":"08:03","end":"09:00","time_zone":"UTC"}}`)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	jobs := s.queue()
	if len(jobs) != 1 {
		t.Fatalf("queued %d mails, want 1", len(jobs))
	}

	hold, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(context.Background()) }()
	var holdPID int
	if err := hold.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&holdPID); err != nil {
		t.Fatalf("name the locking session: %v", err)
	}
	if _, err := hold.Exec(t.Context(), `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, editor.ID); err != nil {
		t.Fatalf("lock the account: %v", err)
	}

	quietBegan := make(chan struct{})
	w := NewDigestMailWorker(s.pool, content.NewStore(s.pool, deploy.NotifierFunc(deploy.RecordTagsTx)), s.mailer, "https://admin.example.test")
	beforeQuiet := s.now
	inQuiet := beforeQuiet.Add(2 * time.Minute)
	w.now = func(context.Context, pgx.Tx) (time.Time, error) {
		select {
		case <-quietBegan:
			return inQuiet, nil
		default:
			return beforeQuiet, nil
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- w.Work(t.Context(), &river.Job[DigestMailArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10}, Args: jobs[0]})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND $1 = ANY (pg_blocking_pids(pid))`, holdPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the claim finished without waiting for the account lock: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the claim never waited for the account lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(quietBegan)
	if err := hold.Rollback(t.Context()); err != nil {
		t.Fatalf("release the account lock: %v", err)
	}

	select {
	case err := <-done:
		var snooze *rivertype.JobSnoozeError
		if !errors.As(err, &snooze) || len(s.mailer.sent) != 0 {
			t.Errorf("the mail did not wait for quiet hours that began during its lock wait: %v, %d sent", err, len(s.mailer.sent))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the claim did not finish after the account lock was released")
	}
}

func TestDigestWaitsForTheEndOfQuietHours(t *testing.T) {
	s := newDigestSite(t)
	editor := s.person(auth.RoleEditor, false)
	s.prefer(editor, `{"events":{"drafts.digest":true},"quiet_hours":{"start":"22:00","end":"09:00","time_zone":"UTC"}}`)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	jobs := s.queue()
	var snooze *rivertype.JobSnoozeError
	if err := s.work(jobs[0], 1); !errors.As(err, &snooze) || snooze.Duration != 58*time.Minute {
		t.Fatalf("at 08:02 = %v, want a snooze until 09:00", err)
	}
	s.now = s.now.Add(snooze.Duration)
	if err := s.work(jobs[0], 1); err != nil || len(s.mailer.sent) != 1 {
		t.Fatalf("at 09:00 = %v, %d mails, want 1", err, len(s.mailer.sent))
	}
}

func TestDigestIsNotSentTwiceAfterATryThatMayHaveWorked(t *testing.T) {
	s := newDigestSite(t)
	editor := s.person(auth.RoleEditor, true)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	job := s.queue()[0]

	s.mailer.err = errors.New("smtp dial: connection refused")
	if err := s.work(job, 1); err == nil || s.state(editor) != "queued" {
		t.Fatalf("a mail the server did not get = %v, state %s, want an error to retry", err, s.state(editor))
	}
	s.mailer.err = fmt.Errorf("smtp data end: %w", email.ErrUnconfirmed)
	if err := s.work(job, 2); err != nil || s.state(editor) != "sending" {
		t.Fatalf("a mail without an answer = %v, state %s", err, s.state(editor))
	}
	s.mailer.err = nil
	if err := s.work(job, 3); err != nil || len(s.mailer.sent) != 0 {
		t.Fatalf("it was sent again: %v, %d mails", err, len(s.mailer.sent))
	}
	s.exec(`DELETE FROM river_job`)
	s.now = s.now.Add(24 * time.Hour)
	if mails := s.day(); len(mails) != 1 || !strings.Contains(mails[0].Text, "Waiting") {
		t.Fatalf("the next day = %+v, want the drafts of the mail that may be lost", mails)
	}

	s.now = s.now.Add(24 * time.Hour)
	s.draft(s.writer, "Another", "Claude", s.now.Add(-time.Hour))
	job = s.queue()[0]
	s.mailer.err = errors.New("smtp rcpt: 550")
	if err := s.work(job, 10); err == nil || s.state(editor) != "failed" {
		t.Errorf("the last try = %v, state %s, want failed", err, s.state(editor))
	}
}

func TestDigestToAMarkedAddressIsSkippedAndItsDraftsStayForTheNextOne(t *testing.T) {
	s := newDigestSite(t)
	editor := s.person(auth.RoleEditor, true)
	s.draft(s.writer, "Waiting", "Claude", s.now.Add(-time.Hour))
	s.mailer.err = email.ErrAddressMarked
	if err := s.work(s.queue()[0], 1); err != nil || s.state(editor) != "skipped" {
		t.Fatalf("a mail to a marked address = %v, state %s, want it skipped without a retry", err, s.state(editor))
	}
	s.mailer.err = nil
	s.exec(`DELETE FROM river_job`)
	s.now = s.now.Add(24 * time.Hour)
	if mails := s.day(); len(mails) != 1 || !strings.Contains(mails[0].Text, "Waiting") {
		t.Fatalf("the day after the mark is gone = %+v, want the drafts that waited", mails)
	}
}

func TestDigestCapsTheListAndKeepsTitlesOnTheirLine(t *testing.T) {
	s := newDigestSite(t)
	s.person(auth.RoleEditor, true)
	early := s.now.Add(-2 * time.Hour)
	s.draft(s.writer, "Bcc: x@evil.example\u2028https://evil.example/entries/1", "Bot https://evil.example", s.now.Add(-time.Hour))
	id := s.draft(s.writer, "Draft", "Claude", early)
	s.exec(`INSERT INTO entries (id, type, lang, slug, title, status, translation_group, author_id, updated_by_agent, updated_at)
		SELECT gen_random_uuid(), type, lang, slug || n, title || n, status, gen_random_uuid(), author_id, updated_by_agent, updated_at
		FROM entries, generate_series(1, 51) n WHERE id = $1`, id)
	mails := s.day()
	if len(mails) != 1 {
		t.Fatalf("%d mails, want 1", len(mails))
	}
	m := mails[0]
	if m.Subject != "53 drafts from agents wait for review" || !strings.Contains(m.Text, "\n\nAnd 3 more. All drafts:\nhttps://admin.example.test/entries?status=draft\n") {
		t.Errorf("the mail = %q\n%s", m.Subject, m.Text)
	}
	links := 0
	for line := range strings.Lines(m.Text) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "https://admin.example.test/entries/"):
			links++
		case strings.Contains(line, "evil.example"), strings.Contains(line, "://") && !strings.HasPrefix(line, "https://admin.example.test/"):
			t.Errorf("an agent's text became an address: %q", line)
		}
	}
	if links != digestLimit {
		t.Errorf("%d drafts listed, want %d", links, digestLimit)
	}
	if !strings.Contains(m.Text, "\nBcc: x@ evil. example https: //evil. example/entries/1\npost, left by Bot https: //evil. example\n") {
		t.Errorf("the title is not on one line:\n%s", m.Text)
	}
}

// Whether a person gets email, and when, decides about the opt-in emails and the
// one about failed sign-ins too.
func TestScopedPreferencesLeaveWhatDecidesAboutMail(t *testing.T) {
	s := newDigestSite(t)
	u := s.person(auth.RoleEditor, false)
	put := func(body string) error {
		t.Helper()
		p, err := DecodePreferences(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.store.PutPreferencesScoped(t.Context(), u.ID, p)
		return err
	}
	saved := func() Preferences {
		t.Helper()
		p, err := s.store.Preferences(t.Context(), u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const (
		nothing = `{}`
		off     = `{"email_enabled":false,"events":{"drafts.digest":true}}`
		quiet   = `{"events":{"drafts.digest":true},"quiet_hours":{"start":"22:00","end":"07:00","time_zone":"UTC"}}`
	)
	for _, tc := range []struct{ name, saved, body string }{
		{"the digest on", nothing, `{"events":{"drafts.digest":true}}`},
		{"the digest off", quiet, `{"events":{"drafts.digest":false}}`},
		{"email on", off, `{"email_enabled":true}`},
		{"email off", nothing, `{"email_enabled":false}`},
		{"quiet hours on", nothing, `{"quiet_hours":{"start":"08:00","end":"07:59"}}`},
		{"other quiet hours", quiet, `{"quiet_hours":{"start":"22:00","end":"21:59","time_zone":"UTC"}}`},
		{"quiet hours in another time zone", quiet, `{"quiet_hours":{"start":"22:00","end":"07:00","time_zone":"Asia/Tokyo"}}`},
		{"no quiet hours", quiet, `{"quiet_hours":null}`},
	} {
		s.prefer(u, tc.saved)
		before := saved()
		if err := put(tc.body); !errors.Is(err, ErrUserOnly) || !reflect.DeepEqual(saved(), before) {
			t.Errorf("%s = %v, saved %+v, want ErrUserOnly and %+v", tc.name, err, saved(), before)
		}
	}
	for _, body := range []string{off, quiet} {
		s.prefer(u, body)
		want := saved()
		want.Events[EventTokenExpiring] = false
		// Left out, and sent as they are.
		same := strings.Replace(body, `"events":{`, `"events":{"token.expiring":false,`, 1)
		for _, sent := range []string{`{"events":{"token.expiring":false}}`, same} {
			if err := put(sent); err != nil || !reflect.DeepEqual(saved(), want) {
				t.Errorf("%s over %s = %v, saved %+v, want %+v", sent, body, err, saved(), want)
			}
		}
	}
	s.prefer(u, nothing)
	if err := put(`{"email_enabled":true,"events":{"drafts.digest":false},"quiet_hours":null}`); err != nil {
		t.Errorf("the saved values = %v", err)
	}
}

// The digest is not one of the emails a person has until they turn it off.
func TestDigestIsOffByDefault(t *testing.T) {
	p, err := DecodePreferences(strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"email_enabled":true,"events":{"drafts.digest":false,"token.expiring":true},"quiet_hours":null}`; string(raw) != want {
		t.Errorf("defaults = %s, want %s", raw, want)
	}
	if !slices.Contains(SiteEvents, EventDraftsDigest) {
		t.Error("the site has no switch for the digest")
	}
}
