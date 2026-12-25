package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/testdb"
)

const keepTestPassword = "correct horse battery"

const day = 24 * time.Hour

var kept = LoginMetadata{KeepSignedIn: true}

func signInForTest(t *testing.T, store *Store, u User, meta LoginMetadata) LoginResult {
	t.Helper()
	res, err := store.Login(t.Context(), u.Email, keepTestPassword, meta)
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	return res
}

func wantAbout(t *testing.T, what string, got time.Time, want time.Duration) {
	t.Helper()
	if d := time.Until(got) - want; d < -time.Minute || d > time.Minute {
		t.Errorf("%s ends in %s, want about %s", what, time.Until(got).Round(time.Minute), want)
	}
}

// ageSession moves the session behind token back in time.
func ageSession(t *testing.T, pool *pgxpool.Pool, token string, sinceStart, idle time.Duration) {
	t.Helper()
	hash := HashToken(token)
	tag, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET
			created_at = now() - make_interval(secs => $2), last_seen_at = now() - make_interval(secs => $3)
		WHERE token_hash = $1`, hash[:], sinceStart.Seconds(), idle.Seconds())
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("age session: %v, %d rows", err, tag.RowsAffected())
	}
}

func sessionOpen(t *testing.T, store *Store, token string) bool {
	t.Helper()
	_, _, err := store.ResolveSessionPassive(t.Context(), token)
	if err != nil && !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("resolve session: %v", err)
	}
	return err == nil
}

func TestKeepSignedInLimits(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)

	wantAbout(t, "a usual session", signInForTest(t, store, u, LoginMetadata{}).ExpiresAt, day)
	res := signInForTest(t, store, u, kept)
	wantAbout(t, "a kept session", res.ExpiresAt, 90*day)

	_, sess, err := store.ResolveSession(t.Context(), res.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	ends, err := store.SessionEndsAt(t.Context(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "an idle kept session", ends, 30*day)

	for _, tt := range []struct {
		name             string
		meta             LoginMetadata
		sinceStart, idle time.Duration
		open             bool
	}{
		{"usual, idle for an hour", LoginMetadata{}, time.Hour, time.Hour, true},
		{"usual, idle for three hours", LoginMetadata{}, 3 * time.Hour, 3 * time.Hour, false},
		{"usual, older than a day", LoginMetadata{}, 25 * time.Hour, 0, false},
		{"kept, idle for 29 days", kept, 29 * day, 29 * day, true},
		{"kept, idle for 31 days", kept, 31 * day, 31 * day, false},
		{"kept, 89 days old", kept, 89 * day, 0, true},
		{"kept, 91 days old", kept, 91 * day, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token := signInForTest(t, store, u, tt.meta).SessionToken
			ageSession(t, pool, token, tt.sinceStart, tt.idle)
			if got := sessionOpen(t, store, token); got != tt.open {
				t.Errorf("session open = %v, want %v", got, tt.open)
			}
			if err := NewCleanupWorker(pool, 90*day, "").Work(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			hash := HashToken(token)
			var rows int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions WHERE token_hash = $1`, hash[:]).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if (rows == 1) != tt.open {
				t.Errorf("rows after the cleanup = %d, want the session kept: %v", rows, tt.open)
			}
		})
	}
}

// A site policy longer than the kept limits must not be cut short by asking to
// be kept.
func TestKeepSignedInNeverShortensASession(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	if _, err := store.PutSessionPolicy(t.Context(), int((60 * day).Seconds()), int((120 * day).Seconds()), nil); err != nil {
		t.Fatal(err)
	}
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	res := signInForTest(t, store, u, kept)
	wantAbout(t, "a kept session", res.ExpiresAt, 120*day)
	ageSession(t, pool, res.SessionToken, 50*day, 50*day)
	if !sessionOpen(t, store, res.SessionToken) {
		t.Error("a session idle for 50 days ended under a policy of 60")
	}
}

func TestKeptSessionSurvivesRotation(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	if err := store.EnableSessionRotation("test session encryption key"); err != nil {
		t.Fatal(err)
	}
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	token := signInForTest(t, store, u, kept).SessionToken
	ageSession(t, pool, token, 20*day, 20*day)
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET token_created_at = now() - interval '20 days'`); err != nil {
		t.Fatal(err)
	}
	_, sess, err := store.ResolveSession(t.Context(), token)
	if err != nil {
		t.Fatalf("resolve after 20 days: %v", err)
	}
	if sess.RefreshedToken == "" {
		t.Fatal("the token was not rotated")
	}
	if !sessionOpen(t, store, sess.RefreshedToken) || !sessionOpen(t, store, token) {
		t.Error("the new token and the old one inside its grace period must both resolve")
	}
}

func TestKeepSignedInCarriesThroughTwoStep(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u, enrollment := enrolledUser(t, pool, store, "keep@example.test", RoleEditor)
	if _, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}}); err != nil {
		t.Fatal(err)
	}
	for i, tt := range []struct {
		meta LoginMetadata
		want time.Duration
	}{{LoginMetadata{}, day}, {kept, 90 * day}} {
		pending := signInForTest(t, store, u, tt.meta)
		if pending.SecondFactor != SecondFactorVerification {
			t.Fatalf("second factor = %q, want verification", pending.SecondFactor)
		}
		wantAbout(t, "the pending step", pending.ExpiresAt, secondFactorPendingLifetime)
		if sessionOpen(t, store, pending.SessionToken) {
			t.Fatal("a session before its second step opened the admin")
		}
		res, err := store.CompleteTwoFactorLogin(t.Context(), pending.SessionToken, enrollment.RecoveryCodes[i], true, LoginMetadata{})
		if err != nil {
			t.Fatal(err)
		}
		wantAbout(t, "the finished sign-in", res.ExpiresAt, tt.want)
		if tt.meta.KeepSignedIn {
			ageSession(t, pool, res.SessionToken, 20*day, 20*day)
			if !sessionOpen(t, store, res.SessionToken) {
				t.Error("a kept two-step session ended after 20 idle days")
			}
		}
	}
}

func TestKeepSignedInCarriesThroughSingleSignOn(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleAuthor})
	for i, tt := range []struct {
		keep bool
		want time.Duration
	}{{false, day}, {true, 90 * day}} {
		start, err := store.StartOIDCSignIn(t.Context(), "/", tt.keep)
		if err != nil {
			t.Fatal(err)
		}
		code := []string{"code-a", "code-b"}[i]
		p.Issue(start.URL, code, nil)
		res, err := store.FinishOIDCSignIn(t.Context(), stateOf(t, start), start.Binding, code, LoginMetadata{})
		if err != nil {
			t.Fatal(err)
		}
		wantAbout(t, "the single sign-on session", res.ExpiresAt, tt.want)
		sessions, err := store.ListSessions(t.Context(), res.User.ID, uuid.Nil, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := sessions[0]; got.Method != "oidc" || got.KeepSignedIn != tt.keep {
			t.Errorf("session = method %q, kept %v; want oidc, %v", got.Method, got.KeepSignedIn, tt.keep)
		}
	}
}

// Requiring two-step verification for a role must not wait months for the
// sessions kept without it, and a session that used a second factor stays.
func TestRequiredTwoStepEndsTheKeptLimitWithoutIt(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	without := userWithTestPassword(t, pool, store, "without@example.test", RoleEditor)
	with, enrollment := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	author := userWithTestPassword(t, pool, store, "author@example.test", RoleAuthor)

	withoutToken := signInForTest(t, store, without, kept).SessionToken
	authorToken := signInForTest(t, store, author, kept).SessionToken
	res, err := store.CompleteTwoFactorLogin(t.Context(), signInForTest(t, store, with, kept).SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{withoutToken, authorToken, res.SessionToken} {
		ageSession(t, pool, token, 3*day, 3*day)
		if !sessionOpen(t, store, token) {
			t.Fatal("a kept session ended before the rule")
		}
	}
	if _, err := store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}}); err != nil {
		t.Fatal(err)
	}
	if sessionOpen(t, store, withoutToken) {
		t.Error("a kept password session outlived the rule that its role needs two-step verification")
	}
	if !sessionOpen(t, store, res.SessionToken) || !sessionOpen(t, store, authorToken) {
		t.Error("the rule ended a session that used two-step verification, or one of another role")
	}
	if next := signInForTest(t, store, without, kept); next.SecondFactor != SecondFactorEnrollment {
		t.Errorf("next sign-in asks for %q, want enrollment", next.SecondFactor)
	}
}

// The switch reaches sessions that were kept before it was turned off, and a
// choice sent while it is off is not remembered for later.
func TestTurningOffKeepSignedInEndsTheKeptLimit(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	with, enrollment := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	allow := func(on bool) {
		t.Helper()
		if _, err := store.PutSessionPolicy(t.Context(), DefaultSessionIdleSeconds, DefaultSessionAbsoluteSeconds, &on); err != nil {
			t.Fatal(err)
		}
	}
	endsIn := func(what, token string, want time.Duration) {
		t.Helper()
		_, sess, err := store.ResolveSessionPassive(t.Context(), token)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		ends, err := store.SessionEndsAt(t.Context(), sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantAbout(t, what, ends, want)
	}
	idle := signInForTest(t, store, u, kept).SessionToken
	ageSession(t, pool, idle, 3*day, 3*day)
	old := signInForTest(t, store, u, kept).SessionToken
	ageSession(t, pool, old, 3*day, 0)
	fresh := signInForTest(t, store, u, kept).SessionToken
	halfway := signInForTest(t, store, with, kept).SessionToken
	endsIn("a kept session", fresh, 30*day)

	allow(false)
	if sessionOpen(t, store, idle) || sessionOpen(t, store, old) {
		t.Error("a kept session outlived the switch that allowed it")
	}
	endsIn("a kept session after the switch", fresh, 2*time.Hour)
	res, err := store.CompleteTwoFactorLogin(t.Context(), halfway, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "a sign-in that was between its steps", res.ExpiresAt, day)
	late := signInForTest(t, store, u, kept)
	wantAbout(t, "a sign-in that asks while the switch is off", late.ExpiresAt, day)
	sessions, err := store.ListSessions(t.Context(), u.ID, uuid.Nil, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.KeepSignedIn {
			t.Error("the list calls a session kept while the switch is off")
		}
	}

	allow(true)
	endsIn("a session that asked while the switch was off", late.SessionToken, 2*time.Hour)
}

func TestTurningKeepSignedInOnAgainReopensNothing(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	with, enrollment := enrolledUser(t, pool, store, "with@example.test", RoleEditor)
	idle := signInForTest(t, store, u, kept).SessionToken
	ageSession(t, pool, idle, 2*day, 2*day)
	halfway := signInForTest(t, store, with, kept).SessionToken
	turnOffAndOnAgain(t, store)
	if sessionOpen(t, store, idle) {
		t.Error("a kept session that ended with the switch is open again")
	}
	res, err := store.CompleteTwoFactorLogin(t.Context(), halfway, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "a sign-in that was between its steps", res.ExpiresAt, day)
	wantAbout(t, "a sign-in that asks now", signInForTest(t, store, u, kept).ExpiresAt, 90*day)
}

// A session that ended under one rule must not open again when a looser one
// follows, also when the daily cleanup has not run in between.
func TestEndedSessionStaysEndedWhenARuleLoosens(t *testing.T) {
	limits := func(idle, absolute time.Duration, allowKeep *bool) func(*Store) error {
		return func(s *Store) error {
			_, err := s.PutSessionPolicy(t.Context(), int(idle.Seconds()), int(absolute.Seconds()), allowKeep)
			return err
		}
	}
	twoStepFor := func(roles ...Role) func(*Store) error {
		return func(s *Store) error {
			_, err := s.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{RequiredRoles: roles})
			return err
		}
	}
	off := false
	for _, tt := range []struct {
		name             string
		sinceStart, idle time.Duration
		saves            []func(*Store) error
	}{
		{"switch off, then a longer idle time", 6 * time.Hour, 3 * time.Hour,
			[]func(*Store) error{limits(2*time.Hour, day, &off), limits(4*time.Hour, day, nil)}},
		{"switch off and longer times in one save", 40 * day, 35 * day,
			[]func(*Store) error{limits(60*day, 90*day, &off)}},
		{"longer times while the switch stays on", 40 * day, 35 * day,
			[]func(*Store) error{limits(60*day, 90*day, nil)}},
		{"two-step sign-in required, then not", 6 * time.Hour, 3 * time.Hour,
			[]func(*Store) error{twoStepFor(RoleEditor), twoStepFor()}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := NewStore(pool)
			configureTestTwoFactor(t, store)
			u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
			token := signInForTest(t, store, u, kept).SessionToken
			ageSession(t, pool, token, tt.sinceStart, tt.idle)
			for _, save := range tt.saves {
				if err := save(store); err != nil {
					t.Fatal(err)
				}
			}
			if sessionOpen(t, store, token) {
				t.Error("a session that had ended is open again")
			}
		})
	}
}

// Two administrators can save at once. The second save has to delete what ended
// with the first one before its own longer times apply.
func TestLongerTimesSavedWhileTheSwitchGoesOffReopenNothing(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	token := signInForTest(t, store, u, kept).SessionToken
	ageSession(t, pool, token, 6*time.Hour, 3*time.Hour)
	turnOff, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = turnOff.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := turnOff.Exec(t.Context(), `UPDATE session_policy SET allow_keep_signed_in = false`); err != nil {
		t.Fatal(err)
	}
	longer := make(chan error, 1)
	go func() {
		_, err := store.PutSessionPolicy(t.Context(), int((4 * time.Hour).Seconds()), DefaultSessionAbsoluteSeconds, nil)
		longer <- err
	}()
	untilLocked(t, pool, longer)
	if err := turnOff.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-longer; err != nil {
		t.Fatal(err)
	}
	if sessionOpen(t, store, token) {
		t.Error("a session that ended with the switch is open again")
	}
}

func setKeepSignedIn(t *testing.T, store *Store, on bool) {
	t.Helper()
	if _, err := store.PutSessionPolicy(t.Context(), DefaultSessionIdleSeconds, DefaultSessionAbsoluteSeconds, &on); err != nil {
		t.Fatal(err)
	}
}

func turnOffAndOnAgain(t *testing.T, store *Store) {
	t.Helper()
	setKeepSignedIn(t, store, false)
	setKeepSignedIn(t, store, true)
}

// The person can be at the provider for minutes, long enough for the switch to
// change before the callback.
func TestSingleSignOnForgetsAChoiceTheSwitchDidNotAllow(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleAuthor})
	for _, tt := range []struct {
		name      string
		allowed   bool
		meanwhile func(*testing.T, *Store)
	}{
		{"started while off", false, func(t *testing.T, s *Store) { setKeepSignedIn(t, s, true) }},
		{"turned off and on again since", true, turnOffAndOnAgain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setKeepSignedIn(t, store, tt.allowed)
			start, err := store.StartOIDCSignIn(t.Context(), "/", true)
			if err != nil {
				t.Fatal(err)
			}
			tt.meanwhile(t, store)
			p.Issue(start.URL, tt.name, nil)
			res, err := store.FinishOIDCSignIn(t.Context(), stateOf(t, start), start.Binding, tt.name, LoginMetadata{})
			if err != nil {
				t.Fatal(err)
			}
			wantAbout(t, "the single sign-on session", res.ExpiresAt, day)
		})
	}
}

// A sign-in that read the policy just before the switch is turned off must not
// leave a kept session behind for when it is turned on again.
func TestKeptSignInRacingTheSwitch(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	turnOff, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = turnOff.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := turnOff.Exec(t.Context(), `UPDATE session_policy SET allow_keep_signed_in = false`); err != nil {
		t.Fatal(err)
	}
	signedIn := make(chan error, 1)
	go func() {
		_, err := store.Login(t.Context(), u.Email, keepTestPassword, kept)
		signedIn <- err
	}()
	untilLocked(t, pool, signedIn)
	if err := turnOff.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-signedIn; err != nil {
		t.Fatal(err)
	}
	var remembered int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions WHERE keep_signed_in`).Scan(&remembered); err != nil {
		t.Fatal(err)
	}
	if remembered != 0 {
		t.Error("the sign-in stored the choice after the switch was turned off")
	}
}

// untilLocked waits until a query waits for a lock, or until done has a result.
func untilLocked(t *testing.T, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); len(done) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
}

func TestKeptSessionsEndLikeAnyOther(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(t *testing.T, store *Store, u User, current uuid.UUID) error
	}{
		{"password change", func(t *testing.T, store *Store, u User, current uuid.UUID) error {
			return store.ChangePassword(t.Context(), u.ID, current, keepTestPassword, "a different long password")
		}},
		{"password reset", func(t *testing.T, store *Store, u User, _ uuid.UUID) error {
			token, _, err := store.CreateResetToken(t.Context(), u.Email)
			if err != nil {
				return err
			}
			return store.ResetPassword(t.Context(), token, "a different long password")
		}},
		{"sign out everywhere else", func(t *testing.T, store *Store, u User, current uuid.UUID) error {
			return store.RevokeOtherSessions(t.Context(), u.ID, current)
		}},
		{"account turned off", func(t *testing.T, store *Store, u User, _ uuid.UUID) error {
			_, err := store.DeactivateUser(t.Context(), u.ID)
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := NewStore(pool)
			testdb.User(t, pool, "administrator")
			u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
			_, current, err := store.ResolveSession(t.Context(), signInForTest(t, store, u, LoginMetadata{}).SessionToken)
			if err != nil {
				t.Fatal(err)
			}
			token := signInForTest(t, store, u, kept).SessionToken
			if err := tt.end(t, store, u, current.ID); err != nil {
				t.Fatal(err)
			}
			if sessionOpen(t, store, token) {
				t.Error("the kept session is still open")
			}
		})
	}
}

// A kept sign-in whose password was checked just before a change commits waits
// for the change and is then refused, or it would outlive the old password by
// three months.
func TestKeptSignInRacingAPasswordChange(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	newHash, err := hashPassword("another long password")
	if err != nil {
		t.Fatal(err)
	}
	change, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = change.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := change.Exec(t.Context(), `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, newHash); err != nil {
		t.Fatal(err)
	}
	signedIn := make(chan error, 1)
	go func() {
		_, err := store.Login(t.Context(), u.Email, keepTestPassword, kept)
		signedIn <- err
	}()
	untilLocked(t, pool, signedIn)
	if err := change.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-signedIn; !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("sign-in with the old password = %v, want %v", err, ErrInvalidCredentials)
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d sessions signed in with the old password are left", left)
	}
}

// Without the idle rule a kept session would hold a view as another user open
// for longer than the site policy lets a session sit idle.
func TestImpersonationOnAKeptSessionIsNoLongerThanBefore(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	if _, err := store.PutSessionPolicy(t.Context(), 600, 86400, nil); err != nil {
		t.Fatal(err)
	}
	admin := userWithTestPassword(t, pool, store, "admin@example.test", RoleAdministrator)
	editor := userWithTestPassword(t, pool, store, "editor@example.test", RoleEditor)
	token := signInForTest(t, store, admin, kept).SessionToken
	_, sess, err := store.ResolveSession(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		age  string
		want uuid.UUID
	}{
		{"active", `UPDATE admin_sessions SET last_seen_at = now() - interval '9 minutes'`, editor.ID},
		{"idle past the policy", `UPDATE admin_sessions SET last_seen_at = now() - interval '11 minutes'`, admin.ID},
		{"past its own limit", `UPDATE impersonations SET started_at = now() - interval '31 minutes' WHERE ended_at IS NULL`, admin.ID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			imp, err := store.StartImpersonation(t.Context(), &admin, sess.ID, editor.ID, "check")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), tt.age); err != nil {
				t.Fatal(err)
			}
			u, _, err := store.ResolveSession(t.Context(), token)
			if err != nil {
				t.Fatalf("the administrator's own session ended: %v", err)
			}
			if u.ID != tt.want {
				t.Errorf("resolved to %s, want %s", u.ID, tt.want)
			}
			if u.ID == editor.ID {
				if _, err := store.EndImpersonation(t.Context(), sess.ID, ImpersonationEndExit); err != nil {
					t.Fatal(err)
				}
				return
			}
			var cause string
			if err := pool.QueryRow(t.Context(), `SELECT end_cause FROM impersonations WHERE id = $1`, imp.ID).Scan(&cause); err != nil || cause != ImpersonationEndTimeout {
				t.Errorf("end cause = %q, %v; want %q", cause, err, ImpersonationEndTimeout)
			}
		})
	}
}

func stateOf(t *testing.T, start OIDCStart) string {
	t.Helper()
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The callback reads the state and then talks to the provider, and the switch
// can change during that exchange.
func TestSwitchTurnedOffDuringTheProviderExchange(t *testing.T) {
	p := oidctest.New(t)
	store, _ := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleAuthor})
	start, err := store.StartOIDCSignIn(t.Context(), "/", true)
	if err != nil {
		t.Fatal(err)
	}
	flipped := false
	store.oidc.cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" && !flipped {
			flipped = true
			turnOffAndOnAgain(t, store)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	p.Issue(start.URL, "code", nil)
	res, err := store.FinishOIDCSignIn(t.Context(), stateOf(t, start), start.Binding, "code", LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	if !flipped {
		t.Fatal("the switch was not flipped during the exchange")
	}
	wantAbout(t, "the single sign-on session", res.ExpiresAt, day)
}

// The times can be raised after the switch is turned off.
func TestTurningKeepSignedInOffLowersTheStoredEnd(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "keep@example.test", RoleEditor)
	res := signInForTest(t, store, u, kept)
	ageSession(t, pool, res.SessionToken, 5*day, 5*day)
	setKeepSignedIn(t, store, false)
	var lived float64
	if err := pool.QueryRow(t.Context(), `SELECT extract(epoch FROM expires_at - created_at) FROM admin_sessions`).Scan(&lived); err != nil {
		t.Fatal(err)
	}
	wantAbout(t, "the stored end after the start", time.Now().Add(time.Duration(lived)*time.Second), day)
	on := false
	if _, err := store.PutSessionPolicy(t.Context(), int((7 * day).Seconds()), int((30 * day).Seconds()), &on); err != nil {
		t.Fatal(err)
	}
	if sessionOpen(t, store, res.SessionToken) {
		t.Error("longer times reopened a session that had ended")
	}
}

// The database refuses these bytes, and an attempt it cannot store would not be
// counted.
func TestSignInDetailsTheDatabaseRefusesAreReplaced(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "bytes@example.test", RoleEditor)
	meta := LoginMetadata{IPAddress: "1\x00", UserAgent: "a\xff\x00b"}
	if _, err := store.Login(t.Context(), u.Email, "wrong password", meta); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Login = %v, want ErrInvalidCredentials", err)
	}
	var agent string
	if err := pool.QueryRow(t.Context(), `SELECT user_agent FROM login_history WHERE NOT success`).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	if agent != "a\uFFFD\uFFFDb" {
		t.Errorf("stored user agent = %q", agent)
	}
}

func TestRemovingASignInMethodEndsItsSessions(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	u := userWithTestPassword(t, pool, store, "remove@example.test", RoleEditor)
	if err := store.ConfigurePasskeys("localhost", []string{"http://localhost"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		// keeper is the method of the session doing the removal, if any.
		keeper string
		remove func(keep uuid.UUID) error
		want   []string
	}{
		{"authenticator", "totp", func(keep uuid.UUID) error { return store.DisableTwoFactor(t.Context(), u.ID, keep) },
			[]string{"oidc", "passkey", "password", "totp"}},
		{"command line", "", func(uuid.UUID) error { return store.RemoveTwoFactor(t.Context(), u.ID) },
			[]string{"oidc", "passkey", "password"}},
		{"passkey", "passkey", func(keep uuid.UUID) error {
			passkeyID := uuid.New()
			if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
				VALUES ($1, $2, 'localhost', $3, $3)`, passkeyID, u.ID, passkeyID[:]); err != nil {
				t.Fatal(err)
			}
			return store.DeletePasskey(t.Context(), u.ID, passkeyID, keep)
		}, []string{"oidc", "passkey", "password", "recovery_code", "totp"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), `DELETE FROM admin_sessions`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO user_totp (user_id, secret_ciphertext, enabled, recovery_code_hashes)
				VALUES ($1, 'x', true, '[]') ON CONFLICT DO NOTHING`, u.ID); err != nil {
				t.Fatal(err)
			}
			add := func(method string) uuid.UUID {
				t.Helper()
				id := uuid.New()
				if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, second_factor_state, method)
					VALUES ($1, $2, $3, now() + interval '1 hour', 'verified', $4)`, id, u.ID, id[:], method); err != nil {
					t.Fatal(err)
				}
				return id
			}
			var keep uuid.UUID
			if tt.keeper != "" {
				keep = add(tt.keeper)
			}
			// An empty method is a session from before methods were recorded.
			for _, method := range []string{"password", "oidc", "passkey", "totp", "recovery_code", ""} {
				if method != tt.keeper || method == "" {
					add(method)
				}
			}
			if err := tt.remove(keep); err != nil {
				t.Fatal(err)
			}
			rows, err := pool.Query(t.Context(), `SELECT method FROM admin_sessions ORDER BY method`)
			if err != nil {
				t.Fatal(err)
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("sessions left = %q, want %q", got, tt.want)
			}
		})
	}
}

// A view lasts as long as the administrator's own session does: a kept one past
// the site policy's total time, and neither one past its own.
func TestImpersonationEndsWithTheAdministratorsSession(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	admin := userWithTestPassword(t, pool, store, "admin@example.test", RoleAdministrator)
	editor := userWithTestPassword(t, pool, store, "editor@example.test", RoleEditor)
	for _, tt := range []struct {
		name string
		meta LoginMetadata
		age  time.Duration
		open bool
	}{
		{"usual, past the policy's total time", LoginMetadata{}, 8 * day, false},
		{"kept, past the policy's total time", kept, 8 * day, true},
		{"kept, past its own total time", kept, 91 * day, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token := signInForTest(t, store, admin, tt.meta).SessionToken
			_, sess, err := store.ResolveSession(t.Context(), token)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.StartImpersonation(t.Context(), &admin, sess.ID, editor.ID, "check"); err != nil {
				t.Fatal(err)
			}
			ageSession(t, pool, token, tt.age, time.Minute)
			u, _, err := store.ResolveSession(t.Context(), token)
			switch {
			case tt.open && (err != nil || u.ID != editor.ID):
				t.Errorf("resolved %+v, %v; want the viewed user", u, err)
			case !tt.open && !errors.Is(err, ErrInvalidToken):
				t.Errorf("resolved %+v, %v; want the session and its view ended", u, err)
			}
		})
	}
}
