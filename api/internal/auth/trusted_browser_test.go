package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// trustSite is a site with a second step, passkeys and trusted browsers.
type trustSite struct {
	*testing.T
	pool  *pgxpool.Pool
	store *Store
}

func newTrustSite(t *testing.T) trustSite {
	t.Helper()
	pool := testdb.Open(t)
	store := NewStore(pool)
	store.SetEmailJobs(testdb.Jobs(t, pool))
	configureTestTwoFactor(t, store)
	if err := store.ConfigurePasskeys("localhost", []string{"http://localhost"}); err != nil {
		t.Fatal(err)
	}
	s := trustSite{t, pool, store}
	s.save(TwoFactorPolicyInput{AllowTrustedBrowsers: new(true)})
	return s
}

// next is the same site for a test that follows another one: the rules are as
// newTrustSite left them, and only the people are still there.
func (s trustSite) next(t *testing.T) trustSite {
	t.Helper()
	s.T = t
	s.save(TwoFactorPolicyInput{GraceDays: new(0), AllowedMethods: bothMethods, AllowTrustedBrowsers: new(true)})
	return s
}

func (s trustSite) save(in TwoFactorPolicyInput) {
	s.Helper()
	if _, err := s.store.PutTwoFactorPolicy(s.Context(), in); err != nil {
		s.Fatalf("save %+v: %v", in, err)
	}
}

func (s trustSite) exec(sql string, args ...any) {
	s.Helper()
	if _, err := s.pool.Exec(s.Context(), sql, args...); err != nil {
		s.Fatalf("%s: %v", sql, err)
	}
}

func (s trustSite) count(sql string, args ...any) int {
	s.Helper()
	var n int
	if err := s.pool.QueryRow(s.Context(), sql, args...).Scan(&n); err != nil {
		s.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (s trustSite) addPasskey(user uuid.UUID) uuid.UUID {
	s.Helper()
	id := uuid.New()
	s.exec(`INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key) VALUES ($1, $2, 'localhost', $3, $3)`, id, user, id[:])
	return id
}

// pending signs in with the password and returns what the second step needs.
func (s trustSite) pending(u User) LoginResult {
	s.Helper()
	res := signInForTest(s.T, s.store, u, LoginMetadata{})
	if res.SecondFactor != SecondFactorVerification {
		s.Fatalf("sign-in needs %q, want a second step", res.SecondFactor)
	}
	// The code of this half minute may have been used before.
	s.exec(`UPDATE user_totp SET last_used_step = NULL WHERE user_id = $1`, u.ID)
	return res
}

func (s trustSite) trust(u User, secret string) LoginResult {
	s.Helper()
	res, err := s.store.CompleteTwoFactorLogin(s.Context(), s.pending(u).SessionToken, currentCode(s.T, secret), false, LoginMetadata{TrustBrowser: true})
	if err != nil {
		s.Fatalf("second step: %v", err)
	}
	return res
}

// person has a password and an authenticator app, and returns the app's secret.
// It stores the app itself: setting one up hashes ten recovery codes, most of
// the time of a test, and these tests use none.
func (s trustSite) person(role Role) (User, string) {
	s.Helper()
	u := userWithTestPassword(s.T, s.pool, s.store, uuid.NewString()+"@example.test", role)
	secret, err := generateTOTPSecret()
	if err != nil {
		s.Fatal(err)
	}
	encrypted, err := s.store.totpCipher.encrypt(secret)
	if err != nil {
		s.Fatal(err)
	}
	s.exec(`INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled) VALUES ($1, $2, '[]', true)`, u.ID, encrypted)
	return u, secret
}

// trusted makes a browser of u a trusted one and returns its token.
func (s trustSite) trusted(u User) string {
	s.Helper()
	id := uuid.New()
	hash := HashToken(testToken(id))
	s.exec(`INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at) VALUES ($1, $2, $3, now() + interval '30 days')`, id, u.ID, hash[:])
	return testToken(id)
}

// needs is what a sign-in of u with the right password needs next. Unlike
// signInForTest it checks no password, which takes most of a sign-in's time.
func (s trustSite) needs(store *Store, u User) secondStep {
	s.Helper()
	step, err := db.InTx(s.Context(), s.pool, func(tx pgx.Tx) (secondStep, error) {
		return store.secondFactorState(s.Context(), tx, u.ID, "password")
	})
	if err != nil {
		s.Fatalf("second step of a sign-in: %v", err)
	}
	return step
}

func (s trustSite) asksAgain(what string, u User, token string) {
	s.Helper()
	if res := signInForTest(s.T, s.store, u, LoginMetadata{TrustedBrowser: token}); res.SecondFactor != SecondFactorVerification {
		s.Errorf("%s: sign-in on the trusted browser needs %q, want the second step", what, res.SecondFactor)
	}
}

func (s trustSite) skips(what string, u User, token string) LoginResult {
	s.Helper()
	res := signInForTest(s.T, s.store, u, LoginMetadata{TrustedBrowser: token})
	if res.SecondFactor != "" || !sessionOpen(s.T, s.store, res.SessionToken) {
		s.Errorf("%s: sign-in on the trusted browser needs %q, want an open session", what, res.SecondFactor)
	}
	return res
}

func TestTrustedBrowserSkipsOnlyTheSecondStep(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	other, _ := s.person(RoleEditor)
	pending := s.pending(u)
	if !pending.CanTrustBrowser || pending.SecondFactorMethod != SecondStepApp {
		t.Errorf("challenge = %+v, want an authenticator code and the choice to trust", pending)
	}
	plain, err := s.store.CompleteTwoFactorLogin(t.Context(), pending.SessionToken, currentCode(t, secret), false, LoginMetadata{})
	if err != nil || plain.TrustedBrowserToken != "" {
		t.Fatalf("without the choice = token %q, %v; want none", plain.TrustedBrowserToken, err)
	}

	trusted := s.trust(u, secret)
	token := trusted.TrustedBrowserToken
	if token == "" {
		t.Fatal("no token for the trusted browser")
	}
	wantAbout(t, "the trust", trusted.TrustedBrowserExpires, 30*day)
	hash := HashToken(token)
	if n := s.count(`SELECT count(*) FROM trusted_browsers WHERE token_hash = $1 AND user_id = $2`, hash[:], u.ID); n != 1 {
		t.Errorf("%d rows hold the hash of the token, want 1", n)
	}

	for _, meta := range []LoginMetadata{{}, {TrustedBrowser: token}} {
		if res, err := s.store.Login(t.Context(), u.Email, "wrong password!!", meta); !errors.Is(err, ErrInvalidCredentials) || res.SecondFactor != "" || res.CanTrustBrowser {
			t.Errorf("wrong password with token %t = %+v, %v; want only ErrInvalidCredentials", meta.TrustedBrowser != "", res, err)
		}
	}
	if n := s.count(`SELECT count(*) FROM trusted_browsers WHERE last_used_at IS NOT NULL`); n != 0 {
		t.Error("a wrong password used the trust")
	}
	if n := s.count(`SELECT count(*) FROM login_history WHERE user_id = $1 AND NOT success AND method = 'password'`, u.ID); n != 2 {
		t.Errorf("%d failed passwords counted, want 2", n)
	}

	s.asksAgain("somebody else", other, token)
	s.asksAgain("a made up token", u, strings.Repeat("0", 64))
	s.asksAgain("a token that is none", u, "0'")

	s.exec(`UPDATE trusted_browsers SET created_at = created_at - interval '29 days', expires_at = expires_at - interval '29 days'`)
	s.skips("on day 29", u, token)
	list, err := s.store.ListTrustedBrowsers(t.Context(), u.ID, token, 50, 0)
	if err != nil || len(list) != 1 || !list[0].Current || list[0].LastUsedAt == nil {
		t.Fatalf("trusted browsers = %+v, %v; want this one with a last use", list, err)
	}
	wantAbout(t, "the trust after a use", list[0].ExpiresAt, day)
	if n := s.count(`SELECT count(*) FROM login_history WHERE user_id = $1 AND success AND method = 'trusted_browser'`, u.ID); n != 1 {
		t.Errorf("%d sign-ins recorded for the trusted browser, want 1", n)
	}
	s.exec(`UPDATE trusted_browsers SET expires_at = expires_at - interval '1 day'`)
	s.asksAgain("after 30 days", u, token)
	if list, err := s.store.ListTrustedBrowsers(t.Context(), u.ID, token, 50, 0); err != nil || len(list) != 0 {
		t.Errorf("trusted browsers after 30 days = %+v, %v; want none", list, err)
	}
	if err := NewCleanupWorker(s.pool, 90*day, "localhost").Work(t.Context(), &river.Job[CleanupArgs]{}); err != nil {
		t.Fatal(err)
	}
	if n := s.count(`SELECT count(*) FROM trusted_browsers`); n != 0 {
		t.Errorf("%d ended rows after the cleanup, want 0", n)
	}
}

func TestTrustIsOffUntilTheSiteAllowsIt(t *testing.T) {
	s := newTrustSite(t)
	s.exec(`DELETE FROM two_factor_policy`)
	u, secret := s.person(RoleEditor)
	if s.pending(u).CanTrustBrowser {
		t.Error("a new site offers to trust a browser")
	}
	if res := s.trust(u, secret); res.TrustedBrowserToken != "" || s.count(`SELECT count(*) FROM trusted_browsers`) != 0 {
		t.Error("a new site trusted a browser")
	}
}

func TestWhatEndsTrust(t *testing.T) {
	const newPassword = "another long passphrase"
	type person struct {
		User
		secret  string
		session uuid.UUID
	}
	policy := func(in TwoFactorPolicyInput) func(trustSite, person) error {
		return func(s trustSite, _ person) error {
			_, err := s.store.PutTwoFactorPolicy(s.Context(), in)
			return err
		}
	}
	setRole := func(role Role) func(trustSite, person) error {
		return func(s trustSite, u person) error {
			_, err := s.store.UpdateUser(s.Context(), u.ID, UserChange{Role: &role})
			return err
		}
	}
	const unfinishedApp = `UPDATE user_totp SET enabled = false WHERE user_id = $1`
	site := newTrustSite(t)
	for _, tt := range []struct {
		name string
		do   func(trustSite, person) error
		// stays is true for what must leave the trust alone.
		stays bool
	}{
		{"password change", func(s trustSite, u person) error {
			return s.store.ChangePassword(s.Context(), u.ID, u.session, keepTestPassword, newPassword)
		}, false},
		{"password reset", func(s trustSite, u person) error {
			token, _, err := s.store.CreateResetToken(s.Context(), u.Email)
			if err != nil {
				return err
			}
			return s.store.ResetPassword(s.Context(), token, newPassword)
		}, false},
		{"turning two-step off", func(s trustSite, u person) error { return s.store.DisableTwoFactor(s.Context(), u.ID, u.session) }, false},
		{"setting the app up next to a passkey", func(s trustSite, u person) error {
			s.exec(unfinishedApp, u.ID)
			s.addPasskey(u.ID)
			return s.store.CompleteTwoFactorEnrollment(s.Context(), u.ID, u.session, currentCode(s.T, u.secret))
		}, false},
		{"setting the app up at sign-in", func(s trustSite, u person) error {
			s.exec(unfinishedApp, u.ID)
			waiting := testToken(openTestSession(s.T, s.pool, u.ID, "pending_enrollment"))
			_, err := s.store.CompleteTwoFactorLogin(s.Context(), waiting, currentCode(s.T, u.secret), false, LoginMetadata{})
			return err
		}, false},
		{"two-step reset", func(s trustSite, u person) error { return s.store.ResetTwoFactor(s.Context(), u.ID) }, false},
		{"removing a passkey", func(s trustSite, u person) error {
			return s.store.DeletePasskey(s.Context(), u.ID, s.addPasskey(u.ID), u.session)
		}, false},
		{"another role", setRole(RoleAuthor), false},
		{"signing out everywhere else", func(s trustSite, u person) error {
			return s.store.RevokeOtherSessions(s.Context(), u.ID, u.session)
		}, false},
		{"deactivation", func(s trustSite, u person) error {
			if _, err := s.store.DeactivateUser(s.Context(), u.ID); err != nil {
				return err
			}
			_, err := s.store.ReactivateUser(s.Context(), u.ID)
			return err
		}, false},
		{"the site turning the choice off", policy(TwoFactorPolicyInput{AllowTrustedBrowsers: new(false)}), false},
		{"a method that stops counting", policy(TwoFactorPolicyInput{AllowedMethods: appOnly}), false},
		{"removing all", func(s trustSite, u person) error { return s.store.RemoveTrustedBrowsers(s.Context(), u.ID) }, false},
		{"removing this one", func(s trustSite, u person) error {
			list, err := s.store.ListTrustedBrowsers(s.Context(), u.ID, "", 50, 0)
			if err != nil || len(list) != 1 {
				s.Fatalf("trusted browsers = %+v, %v; want one", list, err)
			}
			return s.store.RemoveTrustedBrowser(s.Context(), u.ID, list[0].ID)
		}, false},
		{"a restore from the admin", func(s trustSite, _ person) error {
			before := uuid.New()
			s.exec(`INSERT INTO backups (id, kind) VALUES ($1, 'pre_restore')`, before)
			s.exec(`INSERT INTO restore_drills (id, kind, status, started_at, pre_restore_backup) VALUES ($1, 'restore', 'succeeded', now(), $2)`, uuid.New(), before)
			return nil
		}, false},

		{"no more publishing", func(s trustSite, u person) error {
			_, err := s.store.UpdateUser(s.Context(), u.ID, UserChange{CanPublish: new(false)})
			return err
		}, true},
		{"signing out here", func(s trustSite, u person) error { return s.store.DeleteSession(s.Context(), u.session) }, true},
		{"signing out one session", func(s trustSite, u person) error { return s.store.RevokeSession(s.Context(), u.ID, u.session) }, true},
		{"new days and roles", policy(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(3)}), true},
		{"the same methods", policy(TwoFactorPolicyInput{AllowedMethods: []string{SecondStepPasskey, SecondStepApp}}), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := site.next(t)
			var u person
			u.User, u.secret = s.person(RoleEditor)
			u.session = openTestSession(t, s.pool, u.ID, "verified")
			token := s.trusted(u.User)
			if err := tt.do(s, u); err != nil {
				t.Fatal(err)
			}
			s.save(TwoFactorPolicyInput{AllowTrustedBrowsers: new(true)})
			if tt.stays {
				s.skips(tt.name, u.User, token)
				return
			}
			// Whatever took the second step or the password away, both are back.
			s.exec(`INSERT INTO user_totp (user_id, secret_ciphertext, enabled, recovery_code_hashes) VALUES ($1, 'x', true, '[]') ON CONFLICT DO NOTHING`, u.ID)
			setTestPassword(t, s.pool, u.ID)
			s.asksAgain(tt.name, u.User, token)
		})
	}
}

// The list on Account security holds every browser, so nobody can have more.
// The trust stands for a method that counts, not for the code of an app that
// stopped counting, which is what is left once the passkey is refused.
func TestTrustDoesNotReplaceAnAppThatStoppedCounting(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(0), AllowedMethods: passkeyOnly, AllowTrustedBrowsers: new(true)})
	u, _ := s.person(RoleEditor)
	passkey := s.addPasskey(u.ID)
	token := s.trusted(u)
	s.skips("while the passkey counts", u, token)
	s.exec(`UPDATE passkey_credentials SET clone_warning = true WHERE id = $1`, passkey)
	s.asksAgain("after the passkey was marked as cloned", u, token)
}

func TestTheOldestTrustedBrowserMakesRoom(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	other, _ := s.person(RoleEditor)
	theirs, oldest, second := s.trusted(other), s.trusted(u), s.trusted(u)
	s.exec(`INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at)
		SELECT gen_random_uuid(), $1, sha256(n::text::bytea), now() + interval '30 days' FROM generate_series(3, 50) n`, u.ID)
	s.skips("the oldest of fifty", u, oldest)
	newest := s.trust(u, secret).TrustedBrowserToken
	list, err := s.store.ListTrustedBrowsers(t.Context(), u.ID, newest, 100, 0)
	if err != nil || len(list) != 50 || !list[0].Current {
		t.Errorf("%d browsers, %v; want 50 with the new one first", len(list), err)
	}
	s.asksAgain("the oldest", u, oldest)
	s.skips("the second oldest", u, second)
	s.skips("the newest", u, newest)
	s.skips("somebody else's", other, theirs)
}

// Two sign-ins at the same moment both see 49 browsers.
func TestTwoSignInsKeepTheLimitOfTrustedBrowsers(t *testing.T) {
	s := newTrustSite(t)
	u, _ := s.person(RoleEditor)
	s.exec(`INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at)
		SELECT gen_random_uuid(), $1, sha256(n::text::bytea), now() + interval '30 days' FROM generate_series(1, 49) n`, u.ID)
	trust := func(tx pgx.Tx) error {
		if _, err := s.store.lockSecondStep(t.Context(), tx, u.ID, false); err != nil {
			return err
		}
		return trustBrowser(t.Context(), tx, u.ID, LoginMetadata{}, &LoginResult{})
	}
	first, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(t.Context()) }()
	if err := trust(first); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	started := make(chan uint32, 1)
	go func() {
		conn, err := s.pool.Acquire(t.Context())
		if err != nil {
			second <- err
			return
		}
		defer conn.Release()
		tx, err := conn.Begin(t.Context())
		if err != nil {
			second <- err
			return
		}
		started <- conn.Conn().PgConn().PID()
		err = trust(tx)
		if err == nil {
			err = tx.Commit(t.Context())
		} else {
			_ = tx.Rollback(t.Context())
		}
		second <- err
	}()
	firstPID := first.Conn().PgConn().PID()
	var secondPID uint32
	select {
	case secondPID = <-started:
	case err := <-second:
		t.Fatal(err)
	}
	waited := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var blocks bool
		if err := s.pool.QueryRow(t.Context(), `SELECT $2 = ANY (pg_blocking_pids($1::int))`, secondPID, firstPID).Scan(&blocks); err != nil {
			t.Fatal(err)
		}
		if blocks {
			waited = true
			break
		}
		if len(second) != 0 {
			break
		}
	}
	if err := first.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if !waited {
		t.Fatal("the second sign-in never waited for the first")
	}
	if n := s.count(`SELECT count(*) FROM trusted_browsers WHERE user_id = $1`, u.ID); n != 50 {
		t.Errorf("%d trusted browsers, want 50", n)
	}
}

// A trusted sign-in touches expired sessions before the browser it uses, the
// order of a sign-in that trusts a new browser.
func TestATrustedSignInDeletesExpiredSessionsFirst(t *testing.T) {
	s := newTrustSite(t)
	u, _ := s.person(RoleEditor)
	token := s.trusted(u)
	expired := openTestSession(t, s.pool, u.ID, "verified")
	s.exec(`UPDATE admin_sessions SET expires_at = now() - interval '1 hour' WHERE id = $1`, expired)
	testdb.LocksInOrder(t, s.pool, func() error {
		_, err := s.store.Login(t.Context(), u.Email, keepTestPassword, LoginMetadata{TrustedBrowser: token})
		return err
	}, `SELECT 1 FROM admin_sessions WHERE id = $1 FOR UPDATE`, expired,
		`SELECT 1 FROM trusted_browsers WHERE user_id = $1 FOR UPDATE`, u.ID)
}

// Whatever ends the trust while a sign-in waits for it wins, whether the sign-in
// uses the trust or is about to ask for it.
func TestEndingTrustWinsOverASignInInFlight(t *testing.T) {
	const lockUser = `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`
	const lockRules = `SELECT 1 FROM session_policy WHERE id = $1 FOR UPDATE`
	const trustedBrowsers = `SELECT count(*) FROM trusted_browsers WHERE user_id = $1`
	author := RoleAuthor
	site := newTrustSite(t)
	for _, tt := range []struct {
		name, lock string
		do         func(s trustSite, u User, session uuid.UUID) error
		// signIn is how a password sign-in with the trusted browser ends.
		signIn error
		// step is how the second step that asks for trust ends.
		step error
	}{
		{"password change", lockUser, func(s trustSite, u User, session uuid.UUID) error {
			return s.store.ChangePassword(s.Context(), u.ID, session, keepTestPassword, "another long passphrase")
		}, ErrInvalidCredentials, ErrInvalidToken},
		{"role change", lockUser, func(s trustSite, u User, _ uuid.UUID) error {
			_, err := s.store.UpdateUser(s.Context(), u.ID, UserChange{Role: &author})
			return err
		}, nil, ErrInvalidToken},
		{"reset", lockUser, func(s trustSite, u User, _ uuid.UUID) error { return s.store.ResetTwoFactor(s.Context(), u.ID) }, nil, ErrInvalidTwoFactorCode},
		{"signing out everywhere else", lockUser, func(s trustSite, u User, session uuid.UUID) error {
			return s.store.RevokeOtherSessions(s.Context(), u.ID, session)
		}, nil, ErrInvalidToken},
		{"the site turning the choice off", lockRules, func(s trustSite, _ User, _ uuid.UUID) error {
			_, err := s.store.PutTwoFactorPolicy(s.Context(), TwoFactorPolicyInput{AllowTrustedBrowsers: new(false)})
			return err
		}, nil, nil},
	} {
		id := func(u User) any {
			if tt.lock == lockRules {
				return true
			}
			return u.ID
		}
		// secondStep gives the second step of a sign-in that waits for it.
		secondStep := func(s trustSite, u User, secret string) func() error {
			waiting, code := testToken(openTestSession(s.T, s.pool, u.ID, "pending_verification")), currentCode(s.T, secret)
			return func() error {
				_, err := s.store.CompleteTwoFactorLogin(s.Context(), waiting, code, false, LoginMetadata{TrustBrowser: true})
				return err
			}
		}
		t.Run(tt.name+" before a trusted sign-in", func(t *testing.T) {
			s := site.next(t)
			u, _ := s.person(RoleEditor)
			token, session := s.trusted(u), openTestSession(t, s.pool, u.ID, "verified")
			var res LoginResult
			errs := testdb.Queue(t, s.pool, tt.lock, id(u), func() error { return tt.do(s, u, session) }, func() (err error) {
				res, err = s.store.Login(t.Context(), u.Email, keepTestPassword, LoginMetadata{TrustedBrowser: token})
				return err
			})
			if errs[0] != nil || !errors.Is(errs[1], tt.signIn) {
				t.Fatalf("change = %v, sign-in = %v; want nil and %v", errs[0], errs[1], tt.signIn)
			}
			if n := s.count(`SELECT count(*) FROM admin_sessions WHERE user_id = $1 AND method = 'trusted_browser'`, u.ID); n != 0 {
				t.Errorf("the sign-in skipped the second step after the trust ended (%+v)", res)
			}
		})
		t.Run(tt.name+" before a second step", func(t *testing.T) {
			s := site.next(t)
			u, secret := s.person(RoleEditor)
			step, session := secondStep(s, u, secret), openTestSession(t, s.pool, u.ID, "verified")
			errs := testdb.Queue(t, s.pool, tt.lock, id(u), func() error { return tt.do(s, u, session) }, step)
			if errs[0] != nil || !errors.Is(errs[1], tt.step) {
				t.Errorf("change = %v, second step = %v; want nil and %v", errs[0], errs[1], tt.step)
			}
			if n := s.count(trustedBrowsers, u.ID); n != 0 {
				t.Errorf("%d browsers trusted after the change, want 0", n)
			}
		})
		t.Run("a second step before "+tt.name, func(t *testing.T) {
			s := site.next(t)
			u, secret := s.person(RoleEditor)
			step, session := secondStep(s, u, secret), openTestSession(t, s.pool, u.ID, "verified")
			errs := testdb.Queue(t, s.pool, tt.lock, id(u), step, func() error { return tt.do(s, u, session) })
			if errs[0] != nil || errs[1] != nil {
				t.Fatalf("second step = %v, change = %v; want both done", errs[0], errs[1])
			}
			if n := s.count(trustedBrowsers, u.ID); n != 0 {
				t.Errorf("%d browsers trusted after the change, want 0", n)
			}
		})
	}
}

// Every operation takes the user, then the rules, then trusted browsers.
func TestTrustLocksInOneOrder(t *testing.T) {
	const (
		lockUser    = `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`
		lockRules   = `SELECT 1 FROM session_policy WHERE id = $1 FOR UPDATE`
		lockBrowser = `SELECT 1 FROM trusted_browsers WHERE user_id = $1 FOR UPDATE`
	)
	signIn := func(s trustSite, u User, token, _ string) error {
		_, err := s.store.Login(s.Context(), u.Email, keepTestPassword, LoginMetadata{TrustedBrowser: token})
		return err
	}
	secondStep := func(s trustSite, u User, _, secret string) error {
		res, err := s.store.Login(s.Context(), u.Email, keepTestPassword, LoginMetadata{})
		if err != nil {
			return err
		}
		_, err = s.store.CompleteTwoFactorLogin(s.Context(), res.SessionToken, codeAt(s.T, secret, time.Now()), false, LoginMetadata{TrustBrowser: true})
		return err
	}
	removeAll := func(s trustSite, u User, _, _ string) error { return s.store.RemoveTrustedBrowsers(s.Context(), u.ID) }
	off := func(s trustSite, _ User, _, _ string) error {
		_, err := s.store.PutTwoFactorPolicy(s.Context(), TwoFactorPolicyInput{AllowTrustedBrowsers: new(false)})
		return err
	}
	site := newTrustSite(t)
	for _, tt := range []struct {
		name          string
		op            func(s trustSite, u User, token, secret string) error
		first, second string
	}{
		{"trusted sign-in: user, rules", signIn, lockUser, lockRules},
		{"trusted sign-in: rules, browser", signIn, lockRules, lockBrowser},
		{"second step: user, rules", secondStep, lockUser, lockRules},
		{"remove all: user, browser", removeAll, lockUser, lockBrowser},
		{"turn the choice off: rules, browser", off, lockRules, lockBrowser},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := site.next(t)
			u, secret := s.person(RoleEditor)
			token := s.trusted(u)
			id := func(lock string) any {
				if lock == lockRules {
					return true
				}
				return u.ID
			}
			testdb.LocksInOrder(t, s.pool, func() error { return tt.op(s, u, token, secret) }, tt.first, id(tt.first), tt.second, id(tt.second))
		})
	}
}

func TestTrustedBrowserKeepsSomeoneSignedIn(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(0)})
	u, secret := s.person(RoleEditor)
	token := s.trust(u, secret).TrustedBrowserToken
	res := signInForTest(t, s.store, u, LoginMetadata{TrustedBrowser: token, KeepSignedIn: true})
	wantAbout(t, "a kept session of a trusted browser", res.ExpiresAt, 90*day)
	ageSession(t, s.pool, res.SessionToken, 20*day, 10*day)
	if !sessionOpen(t, s.store, res.SessionToken) {
		t.Error("the kept session ended as if it had used no second step")
	}
}

func TestASignInAfterFailuresIsReportedFromATrustedBrowser(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, time.Minute)
	c.check(c.record(0, true, "trusted_browser"))
	if got := c.open(1)[0]; got.SucceededAt == nil {
		t.Errorf("alert = %+v, want the sign-in on it", got)
	}
	c.wantTold(2)

	s := newTrustSite(t)
	s.store.SetSignInAlertJobs(testdb.Jobs(t, s.pool))
	u, secret := s.person(RoleEditor)
	token := s.trust(u, secret).TrustedBrowserToken
	before := len(testdb.QueuedArgs[SignInAlertArgs](t, s.pool, SignInAlertArgs{}.Kind()))
	s.skips("a sign-in", u, token)
	if n := len(testdb.QueuedArgs[SignInAlertArgs](t, s.pool, SignInAlertArgs{}.Kind())); n != before+1 {
		t.Errorf("%d checks queued by a trusted sign-in, want 1", n-before)
	}
}

func TestRemoveTrustedBrowserOfSomebodyElse(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	other, _ := s.person(RoleEditor)
	token := s.trust(u, secret).TrustedBrowserToken
	list, err := s.store.ListTrustedBrowsers(t.Context(), u.ID, "", 50, 0)
	if err != nil || len(list) != 1 || list[0].Current {
		t.Fatalf("trusted browsers = %+v, %v; want one that is not this browser", list, err)
	}
	if err := s.store.RemoveTrustedBrowser(t.Context(), other.ID, list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing somebody else's = %v, want ErrNotFound", err)
	}
	if err := s.store.RemoveTrustedBrowsers(t.Context(), other.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := s.store.ListTrustedBrowsers(t.Context(), other.ID, token, 50, 0); err != nil || len(list) != 0 {
		t.Errorf("somebody else's list = %+v, %v; want empty", list, err)
	}
	s.skips("after somebody else removed theirs", u, token)
}

// The provider vouches for the person, not for the browser, so single sign-on
// never skips a second step.
func TestSingleSignOnAsksOnATrustedBrowser(t *testing.T) {
	p := oidctest.New(t)
	store, pool := oidcTestStore(t, p, OIDCPolicy{DefaultRole: RoleEditor, LinkVerifiedEmail: true})
	configureTestTwoFactor(t, store)
	s := trustSite{t, pool, store}
	s.save(TwoFactorPolicyInput{AllowTrustedBrowsers: new(true)})
	u, _ := s.person(RoleEditor)
	u.Email = "ada@example.test"
	s.exec(`UPDATE users SET email = $2 WHERE id = $1`, u.ID, u.Email)
	token := s.trusted(u)
	s.skips("with the password", u, token)
	state, start := startOIDC(t, store, "/")
	p.Issue(start.URL, "code", nil)
	res, err := store.FinishOIDCSignIn(t.Context(), state, start.Binding, "code", LoginMetadata{TrustedBrowser: token})
	if err != nil || res.User.ID != u.ID || res.SecondFactor != SecondFactorVerification || res.SecondFactorMethod != SecondStepApp {
		t.Errorf("single sign-on = %+v, %v; want the same person and their code", res, err)
	}
}

// Signing somebody out locks their sessions before their trusted browsers.
func TestEndingTrustLocksTheSessionsFirst(t *testing.T) {
	for name, expired := range map[string]bool{"cleanup": true, "one browser removed": false} {
		t.Run(name, func(t *testing.T) {
			s := newTrustSite(t)
			u, _ := s.person(RoleEditor)
			s.trusted(u)
			s.exec(`INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, second_step_at)
				VALUES (gen_random_uuid(), $1, sha256('proved'), now() + interval '1 hour', now() - interval '2 minutes')`, u.ID)
			list, err := s.store.ListTrustedBrowsers(t.Context(), u.ID, "", 50, 0)
			if err != nil || len(list) != 1 {
				t.Fatalf("trusted browsers = %+v, %v; want one", list, err)
			}
			op := func() error { return s.store.RemoveTrustedBrowser(t.Context(), u.ID, list[0].ID) }
			if expired {
				s.exec(`UPDATE trusted_browsers SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, u.ID)
				op = func() error { return NewCleanupWorker(s.pool, time.Hour, "").Work(t.Context(), nil) }
			}
			testdb.LocksInOrder(t, s.pool, op,
				`SELECT 1 FROM admin_sessions WHERE user_id = $1 FOR UPDATE`, u.ID,
				`SELECT 1 FROM trusted_browsers WHERE user_id = $1 FOR UPDATE`, u.ID)
		})
	}
}
