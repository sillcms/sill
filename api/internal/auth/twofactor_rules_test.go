package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/testdb"
)

// requireTwoStep gives the people of role graceDays days, counted from ago.
func requireTwoStep(t *testing.T, pool *pgxpool.Pool, store *Store, role Role, graceDays int, ago time.Duration) {
	t.Helper()
	if _, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{role}, GraceDays: &graceDays}); err != nil {
		t.Fatal(err)
	}
	passTwoStepTime(t, pool, ago)
}

// passTwoStepTime moves the times that deadlines count from back by d.
func passTwoStepTime(t *testing.T, pool *pgxpool.Pool, d time.Duration) {
	t.Helper()
	for _, sql := range []string{
		`UPDATE two_factor_policy SET required_since = (SELECT coalesce(jsonb_object_agg(key, (value #>> '{}')::timestamptz - make_interval(secs => $1)), '{}') FROM jsonb_each(required_since))`,
		`UPDATE two_factor_policy SET app_off_since = app_off_since - make_interval(secs => $1), passkey_off_since = passkey_off_since - make_interval(secs => $1)`,
		`UPDATE users SET role_since = role_since - make_interval(secs => $1), method_off_since = method_off_since - make_interval(secs => $1)`,
	} {
		if _, err := pool.Exec(t.Context(), sql, d.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEveryWayInWaitsForTheTwoStepDeadline(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleEditor})
	configureTestTwoFactor(t, store)
	const newPassword = "another long passphrase"
	inviter := userWithTestPassword(t, pool, store, "inviter@example.test", RoleAdministrator)
	withPassword := func(email, password string) func() (string, error) {
		return func() (string, error) {
			res, err := store.Login(t.Context(), email, password, LoginMetadata{})
			return res.SecondFactor, err
		}
	}
	code := 0
	ways := map[string]func() (string, error){}
	userWithTestPassword(t, pool, store, "password@example.test", RoleEditor)
	ways["password"] = withPassword("password@example.test", keepTestPassword)
	ways["single sign-on"] = func() (string, error) {
		code++
		state, start := startOIDC(t, store, "/")
		id := "code-" + string(rune('a'+code))
		p.Issue(start.URL, id, nil)
		res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, id, LoginMetadata{})
		if refusalReason(err) == OIDCRefusedTwoFactorSetup {
			return SecondFactorEnrollment, nil
		}
		return res.SecondFactor, err
	}
	noMail := false
	_, link, err := store.CreateInvite(t.Context(), inviter.ID, InviteInput{Email: "invited@example.test", Role: "editor", SendEmail: &noMail})
	if err != nil {
		t.Fatal(err)
	}
	_, inviteToken, _ := strings.Cut(link, "#token=")
	if _, err := store.AcceptInvite(t.Context(), AcceptInput{Token: inviteToken, Name: "Invited", Password: newPassword}); err != nil {
		t.Fatal(err)
	}
	ways["accepted invite"] = withPassword("invited@example.test", newPassword)
	reset := userWithTestPassword(t, pool, store, "reset@example.test", RoleEditor)
	resetToken, _, err := store.CreateResetToken(t.Context(), reset.Email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), resetToken, newPassword); err != nil {
		t.Fatal(err)
	}
	ways["password reset"] = withPassword(reset.Email, newPassword)
	apiToken, _, err := store.CreateToken(t.Context(), reset.ID, "automation", nil)
	if err != nil {
		t.Fatal(err)
	}

	check := func(when, want string) {
		t.Helper()
		for name, signIn := range ways {
			if got, err := signIn(); err != nil || got != want {
				t.Errorf("%s %s asks for %q, %v; want %q", name, when, got, err, want)
			}
		}
		if _, _, err := store.ResolveToken(t.Context(), apiToken); err != nil {
			t.Errorf("an API token %s: %v, want it to work as before", when, err)
		}
	}
	check("before the rule", "")
	requireTwoStep(t, pool, store, RoleEditor, 14, 13*day)
	check("on day 13 of 14", "")
	passTwoStepTime(t, pool, day)
	check("after the deadline", SecondFactorEnrollment)
}

// Without a second step nobody stays signed in past their deadline: a session
// from inside the time to set it up ends with it, also under a site policy that
// allows a year, and a kept one from before the rule falls back to the site's own
// times.
func TestSessionsWithoutASecondStepAndTheTwoStepDeadline(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "without@example.test", RoleEditor)
	with, enrollment := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	author := userWithTestPassword(t, pool, store, "author@example.test", RoleAuthor)
	passTwoStepTime(t, pool, 100*day)

	before := signInForTest(t, store, u, kept).SessionToken
	requireTwoStep(t, pool, store, RoleEditor, 14, 4*day)

	wantAbout(t, "a usual session", signInForTest(t, store, u, LoginMetadata{}).ExpiresAt, day)
	keptInTime := signInForTest(t, store, u, kept)
	wantAbout(t, "a kept session", keptInTime.ExpiresAt, 10*day)
	wantAbout(t, "a kept session of another role", signInForTest(t, store, author, kept).ExpiresAt, 90*day)
	res, err := store.CompleteTwoFactorLogin(t.Context(), signInForTest(t, store, with, kept).SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "a kept session with a second step", res.ExpiresAt, 90*day)
	ageSession(t, pool, before, 5*day, 3*day)
	if !sessionOpen(t, store, before) {
		t.Error("a kept session from before the rule ended while the time to set up a second step runs")
	}

	if _, err := store.PutSessionPolicy(t.Context(), int((200 * day).Seconds()), int((300 * day).Seconds()), nil); err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "a session under a policy of 300 days", signInForTest(t, store, u, LoginMetadata{}).ExpiresAt, 10*day)
	if _, err := store.PutSessionPolicy(t.Context(), DefaultSessionIdleSeconds, DefaultSessionAbsoluteSeconds, nil); err != nil {
		t.Fatal(err)
	}

	passTwoStepTime(t, pool, 10*day)
	if sessionOpen(t, store, before) {
		t.Error("a kept session without a second step outlived the deadline")
	}
	ageSession(t, pool, res.SessionToken, 20*day, 20*day)
	if !sessionOpen(t, store, res.SessionToken) {
		t.Error("the deadline ended a kept session that used a second step")
	}
	// More days must not open again what ended.
	thirty := 30
	if _, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: &thirty}); err != nil {
		t.Fatal(err)
	}
	if sessionOpen(t, store, before) {
		t.Error("more days opened a session again that had ended with the deadline")
	}
}

func saveTwoStepRule(t *testing.T, store *Store, graceDays int) {
	t.Helper()
	if _, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: &graceDays}); err != nil {
		t.Fatal(err)
	}
}

// Site times of 300 days leave only the deadline to end these sessions.
func TestFewerDaysEndSessionsWithoutASecondStep(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "without@example.test", RoleEditor)
	with, enrollment := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	if _, err := store.PutSessionPolicy(t.Context(), int((200 * day).Seconds()), int((300 * day).Seconds()), nil); err != nil {
		t.Fatal(err)
	}
	before := signInForTest(t, store, u, LoginMetadata{}).SessionToken
	ageSession(t, pool, before, 11*day, 0)
	requireTwoStep(t, pool, store, RoleEditor, 90, 10*day)
	inTime := map[string]string{
		"a usual session": signInForTest(t, store, u, LoginMetadata{}).SessionToken,
		"a kept session":  signInForTest(t, store, u, kept).SessionToken,
	}
	withStep, err := store.CompleteTwoFactorLogin(t.Context(), signInForTest(t, store, with, LoginMetadata{}).SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}

	saveTwoStepRule(t, store, 20)
	for name, token := range inTime {
		_, sess, err := store.ResolveSession(t.Context(), token)
		if err != nil {
			t.Fatalf("%s with ten days left: %v", name, err)
		}
		ends, err := store.SessionEndsAt(t.Context(), sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantAbout(t, name+" after a cut to 20 days", ends, 10*day)
	}

	saveTwoStepRule(t, store, 5)
	check := func(when string) {
		t.Helper()
		for name, token := range inTime {
			if sessionOpen(t, store, token) {
				t.Errorf("%s without a second step is open %s", name, when)
			}
		}
		if !sessionOpen(t, store, before) {
			t.Errorf("a session from before the rule ended %s", when)
		}
		if !sessionOpen(t, store, withStep.SessionToken) {
			t.Errorf("a session with a second step ended %s", when)
		}
	}
	check("after the days were cut to 5")
	if list, err := store.ListSessions(t.Context(), u.ID, uuid.Nil, 50, 0); err != nil || len(list) != 1 {
		t.Errorf("listed sessions = %+v, %v; want only the one from before the rule", list, err)
	}
	saveTwoStepRule(t, store, 90)
	check("after the days were raised again")
}

// The sign-in reads 90 days and then waits for the save that cuts them.
func TestFewerDaysReachASignInInFlight(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "flight@example.test", RoleEditor)
	requireTwoStep(t, pool, store, RoleEditor, 90, 10*day)
	var res LoginResult
	none := 0
	for i, err := range testdb.Queue(t, pool, `SELECT 1 FROM session_policy WHERE id = $1 FOR UPDATE`, true,
		func() error {
			_, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: &none})
			return err
		},
		func() (err error) {
			res, err = store.Login(t.Context(), u.Email, keepTestPassword, LoginMetadata{})
			return err
		}) {
		if err != nil {
			t.Fatalf("operation %d: %v", i+1, err)
		}
	}
	if res.SecondFactor != "" {
		t.Fatalf("the sign-in asks for %q, so it did not read the rule before the cut", res.SecondFactor)
	}
	if sessionOpen(t, store, res.SessionToken) {
		t.Error("a sign-in that read the old days is open past the deadline in force")
	}
}

// The rule is first saved while the sign-in waits, so it is younger than the
// sign-in's transaction, which still reads it.
func TestFewerDaysReachASignInThatStartedBeforeTheRule(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "early@example.test", RoleEditor)
	var res LoginResult
	testdb.LocksInOrder(t, pool, func() (err error) {
		res, err = store.Login(t.Context(), u.Email, keepTestPassword, kept)
		return err
	}, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, u.ID,
		`INSERT INTO two_factor_policy AS p (id, required_roles, grace_days, required_since)
			VALUES (true, '{editor}', $1, jsonb_build_object('editor', clock_timestamp()))
			ON CONFLICT (id) DO UPDATE SET required_roles = EXCLUDED.required_roles, grace_days = EXCLUDED.grace_days, required_since = EXCLUDED.required_since`, 14)
	wantAbout(t, "a kept session under the new rule", res.ExpiresAt, 14*day)
	if !sessionOpen(t, store, res.SessionToken) {
		t.Fatal("the session ended while the days run")
	}
	saveTwoStepRule(t, store, 0)
	if sessionOpen(t, store, res.SessionToken) {
		t.Error("a session that got the rule's deadline outlived the cut")
	}
}

func TestSignInSeesARoleChangeItWaitedFor(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "promoted@example.test", RoleAuthor)
	requireTwoStep(t, pool, store, RoleAdministrator, 0, 0)
	var res LoginResult
	for i, err := range testdb.Queue(t, pool, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, u.ID,
		func() error {
			_, err := store.UpdateUserRole(t.Context(), u.ID, RoleAdministrator)
			return err
		},
		func() (err error) {
			res, err = store.Login(t.Context(), u.Email, keepTestPassword, LoginMetadata{})
			return err
		}) {
		if err != nil {
			t.Fatalf("operation %d: %v", i+1, err)
		}
	}
	if res.SecondFactor != SecondFactorEnrollment {
		t.Errorf("the sign-in of a new administrator asks for %q, want %q", res.SecondFactor, SecondFactorEnrollment)
	}
	if sessionOpen(t, store, res.SessionToken) {
		t.Error("the session is open before its second step")
	}
}

// The role changes after the sign-in's transaction began, so role_since is later
// than its now().
func TestSignInSeesARoleChangeThatBeganAfterIt(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "later@example.test", RoleAuthor)
	requireTwoStep(t, pool, store, RoleAdministrator, 0, 0)
	var res LoginResult
	testdb.LocksInOrder(t, pool, func() (err error) {
		res, err = store.Login(t.Context(), u.Email, keepTestPassword, LoginMetadata{})
		return err
	}, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, u.ID,
		`UPDATE users SET role = 'administrator', role_since = clock_timestamp() WHERE id = $1`, u.ID)
	if res.SecondFactor != SecondFactorEnrollment {
		t.Errorf("the sign-in of a new administrator asks for %q, want %q", res.SecondFactor, SecondFactorEnrollment)
	}
}

// A server without the key for authenticator secrets asks nobody for a second
// step, so a rule left in its database must not shorten or end a session.
func TestTwoStepRuleOfAServerWithTwoStepSignInOff(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "off@example.test", RoleEditor)
	requireTwoStep(t, pool, store, RoleEditor, 14, 0)
	wantAbout(t, "a kept session", signInForTest(t, store, u, kept).ExpiresAt, 90*day)
	p, err := store.Profile(t.Context(), u.ID)
	if err != nil || p.TwoFactorDeadline != nil {
		t.Errorf("deadline = %v, %v; want none", p.TwoFactorDeadline, err)
	}
	passTwoStepTime(t, pool, 15*day)
	if !sessionOpen(t, store, signInForTest(t, store, u, LoginMetadata{}).SessionToken) {
		t.Error("the deadline ended a session while two-step sign-in is off")
	}
}

func TestSettingUpASecondStepEndsTheTwoStepReminder(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "setup@example.test", RoleEditor)
	requireTwoStep(t, pool, store, RoleEditor, 14, 0)
	deadline := func() *time.Time {
		t.Helper()
		p, err := store.Profile(t.Context(), u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p.TwoFactorDeadline
	}
	if got := deadline(); got == nil {
		t.Fatal("no deadline before the set-up")
	}
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if deadline() == nil {
		t.Error("starting the set-up took the deadline away")
	}
	if err := store.CompleteTwoFactorEnrollment(t.Context(), u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, enrollmentSecret(t, enrollment))); err != nil {
		t.Fatal(err)
	}
	if got := deadline(); got != nil {
		t.Errorf("deadline after the set-up = %s, want none", got)
	}
	if next := signInForTest(t, store, u, LoginMetadata{}); next.SecondFactor != SecondFactorVerification {
		t.Errorf("sign-in after the set-up asks for %q, want verification", next.SecondFactor)
	}
	if err := store.DisableTwoFactor(t.Context(), u.ID, uuid.Nil); err == nil {
		t.Error("a second step that the role needs was turned off before the deadline")
	}
}

type mailbox struct{ sent []Mail }

func (m *mailbox) Send(_ context.Context, mail Mail) error {
	m.sent = append(m.sent, mail)
	return nil
}

func TestTwoStepMails(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	const adminURL = "https://admin.example.test/"
	editor := userWithTestPassword(t, pool, store, "editor@example.test", RoleEditor)
	author := userWithTestPassword(t, pool, store, "author@example.test", RoleAuthor)
	with, _ := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	requireTwoStep(t, pool, store, RoleEditor, 14, 4*day)
	remind := func(id uuid.UUID) []Mail {
		t.Helper()
		box := &mailbox{}
		if err := NewTwoFactorReminderWorker(pool, box, adminURL, store.passkeyRP()).Work(t.Context(), &river.Job[TwoFactorReminderMailArgs]{Args: TwoFactorReminderMailArgs{UserID: id}}); err != nil {
			t.Fatal(err)
		}
		return box.sent
	}
	const link = "https://admin.example.test/account/security\n"
	date := time.Now().Add(10 * day).UTC().Format("2 January 2006")
	sent := remind(editor.ID)
	if len(sent) != 1 || sent[0].To != editor.Email || !strings.Contains(sent[0].Text, "from "+date) || !strings.Contains(sent[0].Text, link) {
		t.Errorf("reminder = %+v, want one to the editor with the link and %s", sent, date)
	}
	if sent = remind(author.ID); len(sent) != 1 || strings.Contains(sent[0].Text, "Your role needs it") {
		t.Errorf("reminder to an author = %+v, want one without a deadline", sent)
	}
	passTwoStepTime(t, pool, 11*day)
	if sent = remind(editor.ID); len(sent) != 1 || !strings.Contains(sent[0].Text, "your next sign-in asks you") {
		t.Errorf("reminder after the deadline = %+v, want it to say so", sent)
	}
	if sent = remind(with.ID); len(sent) != 0 {
		t.Errorf("reminder to someone who set it up meanwhile = %+v, want none", sent)
	}

	box := &mailbox{}
	if err := NewTwoFactorResetWorker(pool, box, adminURL).Work(t.Context(), &river.Job[TwoFactorResetMailArgs]{Args: TwoFactorResetMailArgs{UserID: with.ID}}); err != nil {
		t.Fatal(err)
	}
	if len(box.sent) != 1 || box.sent[0].To != with.Email || !strings.Contains(box.sent[0].Text, "Your password did not change") || !strings.Contains(box.sent[0].Text, link) {
		t.Errorf("reset mail = %+v, want one to the person with the link", box.sent)
	}
}

func TestTwoRemindersAtOnceSendOne(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	store.SetEmailJobs(testdb.Jobs(t, pool))
	u := userWithTestPassword(t, pool, store, "twice@example.test", RoleEditor)
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- store.SendTwoFactorReminder(t.Context(), u.ID)
		}()
	}
	close(start)
	sent, soon := 0, 0
	for range 2 {
		err := <-results
		if _, ok := errors.AsType[ReminderTooSoonError](err); ok {
			soon++
		} else if err == nil {
			sent++
		} else {
			t.Error(err)
		}
	}
	if queued := len(testdb.QueuedArgs[TwoFactorReminderMailArgs](t, pool, TwoFactorReminderMailArgs{}.Kind())); sent != 1 || soon != 1 || queued != 1 {
		t.Errorf("%d sent, %d refused, %d queued; want one of each", sent, soon, queued)
	}
}
