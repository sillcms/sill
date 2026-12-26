package auth

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/testdb"
)

var (
	appOnly     = []string{SecondStepApp}
	passkeyOnly = []string{SecondStepPasskey}
	bothMethods = []string{SecondStepApp, SecondStepPasskey}
)

// Sign-in, the reminder, the deadline on the profile, the counts and the users
// filter say the same about the same person.
func TestEveryPlaceAgreesOnWhoHasASecondStep(t *testing.T) {
	s := newTrustSite(t)
	type person struct {
		name                         string
		app, passkey                 bool
		underApp, underPass, without bool
	}
	people := []person{
		{name: "nothing"},
		{name: "app", app: true, underApp: true, without: true},
		{name: "passkey", passkey: true, underPass: true},
		{name: "both", app: true, passkey: true, underApp: true, underPass: true, without: true},
		{name: "cloned passkey"},
		{name: "passkey of another address"},
	}
	users := map[string]User{}
	for _, p := range people {
		var u User
		if p.app {
			u, _ = s.person(RoleEditor)
		} else {
			u = userWithTestPassword(t, s.pool, s.store, uuid.NewString()+"@example.test", RoleEditor)
		}
		if p.passkey || strings.Contains(p.name, "passkey") {
			s.addPasskey(u.ID)
		}
		users[p.name] = u
	}
	s.exec(`UPDATE passkey_credentials SET clone_warning = true WHERE user_id = $1`, users["cloned passkey"].ID)
	s.exec(`UPDATE passkey_credentials SET rp_id = 'other.example' WHERE user_id = $1`, users["passkey of another address"].ID)

	withoutPasskeys := NewStore(s.pool)
	configureTestTwoFactor(t, withoutPasskeys)
	withoutPasskeys.SetEmailJobs(testdb.Jobs(t, s.pool))
	for _, tt := range []struct {
		name    string
		store   *Store
		methods []string
		has     func(person) bool
	}{
		{"both methods", s.store, bothMethods, func(p person) bool { return p.underApp || p.underPass }},
		{"the app only", s.store, appOnly, func(p person) bool { return p.underApp }},
		{"passkeys only", s.store, passkeyOnly, func(p person) bool { return p.underPass }},
		// The rule asks for passkeys, which this server does not have.
		{"passkeys only on a server without them", withoutPasskeys, passkeyOnly, func(p person) bool { return p.without }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := trustSite{t, s.pool, s.store}
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14), AllowedMethods: tt.methods})
			missing, _, err := tt.store.ListDirectory(t.Context(), UserFilter{SecondStep: "missing", Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			for _, p := range people {
				u, has := users[p.name], tt.has(p)
				if !has {
					want++
				}
				if got, err := tt.store.HasSecondStep(t.Context(), u.ID); err != nil || got != has {
					t.Errorf("%s: HasSecondStep = %t, %v; want %t", p.name, got, err, has)
				}
				if got := !slices.ContainsFunc(missing, func(d DirectoryUser) bool { return d.ID == u.ID }); got != has {
					t.Errorf("%s: the users filter says %t, want %t", p.name, got, has)
				}
				if profile, err := tt.store.Profile(t.Context(), u.ID); err != nil || (profile.TwoFactorDeadline == nil) != has {
					t.Errorf("%s: deadline %v, %v; want one: %t", p.name, profile.TwoFactorDeadline, err, !has)
				}
				s.exec(`UPDATE users SET two_factor_reminded_at = NULL WHERE id = $1`, u.ID)
				if err := tt.store.SendTwoFactorReminder(t.Context(), u.ID); (err != nil) != has {
					t.Errorf("%s: reminder = %v, want a refusal: %t", p.name, err, has)
				}
				box := &mailbox{}
				if err := NewTwoFactorReminderWorker(s.pool, box, "https://admin.example.test", tt.store.passkeyRP()).
					Work(t.Context(), &river.Job[TwoFactorReminderMailArgs]{Args: TwoFactorReminderMailArgs{UserID: u.ID}}); err != nil || (len(box.sent) == 0) != has {
					t.Errorf("%s: %d reminders sent, %v; want one: %t", p.name, len(box.sent), err, !has)
				}
			}
			policy, err := tt.store.GetTwoFactorPolicy(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range policy.People {
				if r.Role == RoleEditor && (r.Without != int64(want) || r.With != int64(len(people)-want)) {
					t.Errorf("counts = %+v, want %d without", r, want)
				}
			}

			passTwoStepTime(t, s.pool, 15*day)
			for _, p := range people {
				step := SecondFactorEnrollment
				appCounts := slices.Contains(tt.methods, SecondStepApp) || tt.store.passkeyRP() == ""
				if tt.has(p) || p.app && !appCounts {
					step = SecondFactorVerification
				}
				if got := s.needs(tt.store, users[p.name]).needs; got != step {
					t.Errorf("%s: sign-in after the deadline needs %q, want %q", p.name, got, step)
				}
			}
			s.save(TwoFactorPolicyInput{AllowedMethods: bothMethods})
		})
	}
}

func TestLosingTheOnlyMethodStartsTheDays(t *testing.T) {
	for _, tt := range []struct {
		name         string
		methods      []string
		set          func(s trustSite) (User, string)
		stays, setUp string
	}{
		{"the app", passkeyOnly, func(s trustSite) (User, string) { return s.person(RoleEditor) }, SecondStepApp, SecondStepPasskey},
		{"the passkey", appOnly, func(s trustSite) (User, string) {
			u := userWithTestPassword(s.T, s.pool, s.store, "passkey@example.test", RoleEditor)
			s.addPasskey(u.ID)
			return u, ""
		}, SecondStepPasskey, SecondStepApp},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTrustSite(t)
			u, secret := tt.set(s)
			late := map[string]User{}
			for _, name := range []string{"nothing", "a passkey of another address"} {
				late[name] = userWithTestPassword(t, s.pool, s.store, uuid.NewString()+"@example.test", RoleEditor)
			}
			s.exec(`UPDATE passkey_credentials SET rp_id = 'old.example' WHERE id = $1`, s.addPasskey(late["a passkey of another address"].ID))
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
			passTwoStepTime(t, s.pool, 100*day)
			if step := s.needs(s.store, u); step.needs != SecondFactorVerification || step.method != tt.stays {
				t.Fatalf("before the change = %q with %q, want %s", step.needs, step.method, tt.stays)
			}

			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.methods})
			res := signInForTest(t, s.store, u, kept)
			var err error
			if tt.stays == SecondStepApp {
				if res.SecondFactor != SecondFactorVerification || res.SecondFactorMethod != SecondStepApp {
					t.Fatalf("right after the change sign-in needs %q with %q, want the app", res.SecondFactor, res.SecondFactorMethod)
				}
				res, err = s.store.CompleteTwoFactorLogin(t.Context(), res.SessionToken, currentCode(t, secret), false, LoginMetadata{})
				if err != nil {
					t.Fatalf("the app code during the days: %v", err)
				}
			} else if res.SecondFactor != "" {
				t.Fatalf("right after the change sign-in needs %q, want the password alone", res.SecondFactor)
			}
			wantAbout(t, "that session", res.ExpiresAt, 14*day)
			profile, err := s.store.Profile(t.Context(), u.ID)
			if err != nil || profile.TwoFactorDeadline == nil {
				t.Fatalf("deadline = %v, %v; want 14 days from now", profile.TwoFactorDeadline, err)
			}
			wantAbout(t, "the time to set another one up", *profile.TwoFactorDeadline, 14*day)
			// Someone who had none that counted gets no new days.
			for name, u := range late {
				if step := s.needs(s.store, u); step.needs != SecondFactorEnrollment {
					t.Errorf("somebody with %s after 100 days needs %q, want set-up", name, step.needs)
				}
			}

			passTwoStepTime(t, s.pool, 10*day)
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.methods})
			passTwoStepTime(t, s.pool, 5*day)
			if sessionOpen(t, s.store, res.SessionToken) {
				t.Error("the session outlived the days")
			}
			wantNeeds, wantMethod := SecondFactorEnrollment, tt.setUp
			if tt.stays == SecondStepApp {
				wantNeeds, wantMethod = SecondFactorVerification, SecondStepApp
			}
			if step := s.needs(s.store, u); step.needs != wantNeeds || step.method != wantMethod {
				t.Errorf("after 15 days, with a save on day 10 = %q with %q, want %s of %s", step.needs, step.method, wantNeeds, wantMethod)
			}
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: bothMethods})
			if step := s.needs(s.store, u); step.needs != SecondFactorVerification {
				t.Errorf("with the method back = %q, want the second step", step.needs)
			}
		})
	}
}

// Whatever deletes a method that stopped counting leaves the days as they were,
// and gives none to someone who had lost nothing that counted.
func TestDeletingAMethodThatStoppedCountingKeepsTheDays(t *testing.T) {
	site := newTrustSite(t)
	for _, tt := range []struct {
		name    string
		methods []string
		remove  func(s trustSite, u User, passkey uuid.UUID) error
	}{
		{"password change", appOnly, func(s trustSite, u User, _ uuid.UUID) error {
			return s.store.ChangePassword(s.Context(), u.ID, openTestSession(s.T, s.pool, u.ID, "verified"), keepTestPassword, "another long passphrase")
		}},
		{"deleted passkey", appOnly, func(s trustSite, u User, passkey uuid.UUID) error {
			return s.store.DeletePasskey(s.Context(), u.ID, passkey, uuid.Nil)
		}},
		{"reset of an app", passkeyOnly, func(s trustSite, u User, _ uuid.UUID) error {
			return s.store.ResetTwoFactor(s.Context(), u.ID)
		}},
		{"reset by an administrator", appOnly, func(s trustSite, u User, _ uuid.UUID) error {
			return s.store.ResetTwoFactor(s.Context(), u.ID)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := site.next(t)
			person := func() (User, uuid.UUID) {
				if slices.Equal(tt.methods, passkeyOnly) {
					u, _ := s.person(RoleEditor)
					return u, uuid.Nil
				}
				u := userWithTestPassword(t, s.pool, s.store, uuid.NewString()+"@example.test", RoleEditor)
				passkey := s.addPasskey(u.ID)
				s.exec(`UPDATE passkey_credentials SET created_at = now() - interval '200 days' WHERE id = $1`, passkey)
				return u, passkey
			}
			u, passkey := person()
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
			passTwoStepTime(t, s.pool, 100*day)
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.methods})
			passTwoStepTime(t, s.pool, 4*day)
			if err := tt.remove(s, u, passkey); err != nil {
				t.Fatal(err)
			}
			profile, err := s.store.Profile(t.Context(), u.ID)
			if err != nil || profile.TwoFactorDeadline == nil {
				t.Fatalf("deadline = %v, %v; want 10 days from now", profile.TwoFactorDeadline, err)
			}
			wantAbout(t, "the days that are left", *profile.TwoFactorDeadline, 10*day)

			passTwoStepTime(t, s.pool, 11*day)
			var over bool
			if err := s.pool.QueryRow(t.Context(), `SELECT `+twoFactorDeadline("$2")+` <= now() FROM users u, two_factor_policy tp
				WHERE u.id = $1 AND tp.id`, u.ID, s.store.passkeyRP()).Scan(&over); err != nil || !over {
				t.Errorf("15 days after the change the days are over = %t, %v", over, err)
			}
		})
	}

	t.Run("a passkey of another address", func(t *testing.T) {
		s := site.next(t)
		u := userWithTestPassword(t, s.pool, s.store, uuid.NewString()+"@example.test", RoleEditor)
		s.exec(`UPDATE passkey_credentials SET rp_id = 'old.example', created_at = now() - interval '200 days' WHERE id = $1`, s.addPasskey(u.ID))
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
		passTwoStepTime(t, s.pool, 100*day)
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: appOnly})
		if err := s.store.ResetTwoFactor(t.Context(), u.ID); err != nil {
			t.Fatal(err)
		}
		if step := s.needs(s.store, u); step.needs != SecondFactorEnrollment {
			t.Errorf("after the reset sign-in needs %q, want set-up", step.needs)
		}
	})
}

// A session from before the change is no longer one with a second step. A browser
// may have been trusted with either method.
func TestAKeptSessionOfAMethodThatStoppedCounting(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
	u, _ := s.person(RoleEditor)
	s.exec(`UPDATE passkey_credentials SET created_at = now() - interval '200 days' WHERE id = $1`, s.addPasskey(u.ID))
	passTwoStepTime(t, s.pool, 100*day)
	for _, tt := range []struct {
		method string
		left   []string
	}{
		{"totp", passkeyOnly}, {"recovery_code", passkeyOnly}, {"trusted_browser", passkeyOnly},
		{"passkey", appOnly}, {"trusted_browser", appOnly},
	} {
		what := tt.method + " with only " + tt.left[0]
		id := openTestSession(t, s.pool, u.ID, "verified")
		s.exec(`UPDATE admin_sessions SET method = $2, keep_signed_in = true, expires_at = now() + interval '90 days' WHERE id = $1`, id, tt.method)
		ageSession(t, s.pool, testToken(id), 3*day, 2*day)
		if !sessionOpen(t, s.store, testToken(id)) {
			t.Fatalf("%s: the kept session is closed while its method counts", what)
		}
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.left})
		if !sessionOpen(t, s.store, testToken(id)) {
			t.Errorf("%s: the kept session ended at once", what)
		}
		s.exec(`UPDATE two_factor_policy SET app_off_since = app_off_since - interval '15 days', passkey_off_since = passkey_off_since - interval '15 days'`)
		ageSession(t, s.pool, testToken(id), 20*day, 2*day)
		if sessionOpen(t, s.store, testToken(id)) {
			t.Errorf("%s: the kept session outlived the days", what)
		}
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: bothMethods})
	}
}

// The rules that hold when a set-up ends decide, not those from when it began.
func TestFinishingTheSetUpOfAnAppThatStoppedCounting(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	s.exec(`UPDATE user_totp SET enabled = false WHERE user_id = $1`, u.ID)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
	passTwoStepTime(t, s.pool, 100*day)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: passkeyOnly})
	s.addPasskey(u.ID)
	token := s.trusted(u)
	open := openTestSession(t, s.pool, u.ID, "verified")
	if err := s.store.CompleteTwoFactorEnrollment(t.Context(), u.ID, open, currentCode(t, secret)); !errors.Is(err, ErrSecondStepNotCounted) {
		t.Errorf("a signed-in person finishes the app = %v, want ErrSecondStepNotCounted", err)
	}
	s.skips("after the refusal", u, token)

	s.exec(`DELETE FROM passkey_credentials`)
	for name, finish := range map[string]func(uuid.UUID) error{
		"on Account security": func(id uuid.UUID) error {
			return s.store.CompleteTwoFactorEnrollment(t.Context(), u.ID, id, currentCode(t, secret))
		},
		"at sign-in": func(id uuid.UUID) error {
			_, err := s.store.CompleteTwoFactorLogin(t.Context(), testToken(id), currentCode(t, secret), false, LoginMetadata{})
			return err
		},
	} {
		if err := finish(openTestSession(t, s.pool, u.ID, "pending_enrollment")); !errors.Is(err, ErrSecondStepNotCounted) {
			t.Errorf("a waiting sign-in finishes the app %s = %v, want ErrSecondStepNotCounted", name, err)
		}
		if step := s.needs(s.store, u); step.needs != SecondFactorEnrollment {
			t.Errorf("then sign-in needs %q, want the set-up", step.needs)
		}
	}
}

// A sign-in that waits for set-up proved only a password.
func TestAWaitingSignInAddsOnlyTheFirstSecondStep(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(0)})
	const unfinishedApp = `UPDATE user_totp SET enabled = false WHERE user_id = $1`
	const waitingSignIns = `SELECT count(*) FROM admin_sessions WHERE user_id = $1 AND second_factor_state = 'pending_enrollment'`
	finishApp := func(u User, session uuid.UUID, secret string) error {
		return s.store.CompleteTwoFactorEnrollment(t.Context(), u.ID, session, currentCode(t, secret))
	}
	signInWithApp := func(u User, session uuid.UUID, secret string) error {
		_, err := s.store.CompleteTwoFactorLogin(t.Context(), testToken(session), currentCode(t, secret), false, LoginMetadata{})
		return err
	}
	for name, finish := range map[string]func(User, uuid.UUID, string) error{"on Account security": finishApp, "at sign-in": signInWithApp} {
		u, secret := s.person(RoleEditor)
		s.exec(unfinishedApp, u.ID)
		waiting := openTestSession(t, s.pool, u.ID, "pending_enrollment")
		s.addPasskey(u.ID)
		if err := finish(u, waiting, secret); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("an app next to a passkey, %s = %v, want ErrInvalidToken", name, err)
		}
		if n := s.count(`SELECT count(*) FROM user_totp WHERE user_id = $1 AND enabled`, u.ID); n != 0 {
			t.Errorf("the app is on, %s", name)
		}

		u, secret = s.person(RoleEditor)
		s.exec(unfinishedApp, u.ID)
		other, _ := s.person(RoleEditor)
		openTestSession(t, s.pool, other.ID, "pending_enrollment")
		openTestSession(t, s.pool, u.ID, "pending_enrollment")
		first := openTestSession(t, s.pool, u.ID, "pending_enrollment")
		if err := finish(u, first, secret); err != nil {
			t.Fatalf("the first second step, %s: %v", name, err)
		}
		if n := s.count(waitingSignIns+` AND id <> $2`, u.ID, first); n != 0 {
			t.Errorf("%d other sign-ins still wait for set-up, %s; want 0", n, name)
		}
		if n := s.count(waitingSignIns, other.ID); n != 1 {
			t.Errorf("%d sign-ins of somebody else wait, %s; want 1", n, name)
		}
	}
	u, secret := s.person(RoleEditor)
	s.exec(unfinishedApp, u.ID)
	ended := openTestSession(t, s.pool, u.ID, "verified")
	if err := s.store.DeleteSession(t.Context(), ended); err != nil {
		t.Fatal(err)
	}
	if err := finishApp(u, ended, secret); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a session that ended = %v, want ErrInvalidToken", err)
	}
}

func TestACodeCountsOnlyWhileItsMethodDoes(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	const recoveryCode = "abcdefghijkl"
	hashes, err := hashRecoveryCodes([]string{recoveryCode})
	if err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE user_totp SET recovery_code_hashes = jsonb_build_array($2::text) WHERE user_id = $1`, u.ID, hashes[0])
	finish := func(pending, code string, recovery bool) error {
		_, err := s.store.CompleteTwoFactorLogin(t.Context(), pending, code, recovery, LoginMetadata{TrustBrowser: true})
		return err
	}
	early := s.pending(u).SessionToken
	earlyRecovery := s.pending(u).SessionToken
	s.save(TwoFactorPolicyInput{AllowedMethods: passkeyOnly})
	if err := finish(early, currentCode(t, secret), false); err != nil {
		t.Errorf("a code after the app stopped counting = %v, want success while it is the only proof", err)
	}
	if err := finish(earlyRecovery, recoveryCode, true); !errors.Is(err, ErrSecondStepNotCounted) {
		t.Errorf("a recovery code of somebody without a method = %v, want ErrSecondStepNotCounted", err)
	}
	s.addPasskey(u.ID)
	res := s.pending(u)
	if res.SecondFactorMethod != SecondStepPasskey {
		t.Errorf("method = %q, want the passkey", res.SecondFactorMethod)
	}
	if err := finish(res.SessionToken, currentCode(t, secret), false); !errors.Is(err, ErrSecondStepNotCounted) {
		t.Errorf("a code instead of the passkey = %v, want ErrSecondStepNotCounted", err)
	}
	if n := s.count(`SELECT count(*) FROM trusted_browsers`); n != 0 {
		t.Errorf("%d browsers trusted by a step that does not count, want 0", n)
	}
	if err := finish(res.SessionToken, recoveryCode, true); err != nil {
		t.Errorf("a recovery code of somebody with a passkey = %v, want success", err)
	}
	if _, err := s.store.StartTwoFactorEnrollment(t.Context(), testdb.User(t, s.pool, "editor")); !errors.Is(err, ErrSecondStepNotCounted) {
		t.Errorf("setting up an app = %v, want ErrSecondStepNotCounted", err)
	}
}

// Someone with only a passkey has no code to give.
func TestACodeOfSomebodyWithOnlyAPasskey(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(0)})
	u := userWithTestPassword(t, s.pool, s.store, "only-passkey@example.test", RoleEditor)
	s.addPasskey(u.ID)
	res := s.pending(u)
	if _, err := s.store.CompleteTwoFactorLogin(t.Context(), res.SessionToken, "123456", false, LoginMetadata{}); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Errorf("a code = %v, want ErrInvalidTwoFactorCode", err)
	}
	if n, err := s.store.CountFailedTwoFactorAttempts(t.Context(), u.ID, day); err != nil || n != 1 {
		t.Errorf("%d failures counted, %v; want 1", n, err)
	}
}

func TestAllowedMethodsThatAreRefused(t *testing.T) {
	s := newTrustSite(t)
	admin := userWithTestPassword(t, s.pool, s.store, "admin@example.test", RoleAdministrator)
	withoutPasskeys := NewStore(s.pool)
	required := []Role{RoleAdministrator}
	refused := func(what string, store *Store, in TwoFactorPolicyInput) {
		t.Helper()
		var invalid ValidationError
		if _, err := store.PutTwoFactorPolicy(t.Context(), in); !errors.As(err, &invalid) || invalid.Field != "allowed_methods" {
			t.Errorf("%s = %v, want a refusal on allowed_methods", what, err)
		}
		if n := s.count(`SELECT count(*) FROM two_factor_policy WHERE app_off_since IS NULL AND passkey_off_since IS NULL`); n != 1 {
			t.Errorf("%s changed the methods", what)
		}
	}
	refused("no method", s.store, TwoFactorPolicyInput{AllowedMethods: []string{}})
	refused("an unknown method", s.store, TwoFactorPolicyInput{AllowedMethods: []string{"sms", SecondStepApp}})
	refused("passkeys on a server without them", withoutPasskeys, TwoFactorPolicyInput{AllowedMethods: passkeyOnly})
	refused("passkeys while no administrator has one", s.store, TwoFactorPolicyInput{RequiredRoles: required, AllowedMethods: passkeyOnly})
	left := testdb.User(t, s.pool, "administrator")
	s.addPasskey(left)
	s.exec(`UPDATE users SET deactivated_at = now() WHERE id = $1`, left)
	refused("passkeys while only a deactivated administrator has one", s.store, TwoFactorPolicyInput{RequiredRoles: required, AllowedMethods: passkeyOnly})
	s.addPasskey(admin.ID)
	s.save(TwoFactorPolicyInput{RequiredRoles: required, AllowedMethods: passkeyOnly})
	policy, err := s.store.GetTwoFactorPolicy(t.Context())
	if err != nil || !slices.Equal(policy.AllowedMethods, passkeyOnly) {
		t.Errorf("methods = %v, %v; want passkeys only", policy.AllowedMethods, err)
	}
	s.save(TwoFactorPolicyInput{RequiredRoles: required})
	if policy, err := s.store.GetTwoFactorPolicy(t.Context()); err != nil || !slices.Equal(policy.AllowedMethods, passkeyOnly) || !*policy.AllowTrustedBrowsers {
		t.Errorf("after a save without them = %v, trust %v, %v; want both unchanged", policy.AllowedMethods, policy.AllowTrustedBrowsers, err)
	}
}

// An app that counts opens a full session, however long ago the role began to need
// a second step. On a server without passkeys it counts whatever the rules say.
func TestASessionOfAnAppThatCountsHasNoDeadline(t *testing.T) {
	withoutPasskeys := func(s trustSite) *Store {
		store := NewStore(s.pool)
		configureTestTwoFactor(s.T, store)
		return store
	}
	for _, tt := range []struct {
		name    string
		store   func(trustSite) *Store
		methods []string
		days    int
	}{
		{"days over", func(s trustSite) *Store { return s.store }, bothMethods, 0},
		{"days running", func(s trustSite) *Store { return s.store }, bothMethods, 14},
		{"passkeys only on a server without them", withoutPasskeys, passkeyOnly, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTrustSite(t)
			u, secret := s.person(RoleEditor)
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: &tt.days, AllowedMethods: tt.methods})
			passTwoStepTime(t, s.pool, day)
			store := tt.store(s)
			res := signInForTest(t, store, u, kept)
			if res.SecondFactor != SecondFactorVerification || res.SecondFactorMethod != SecondStepApp {
				t.Fatalf("sign-in needs %q with %q, want the app", res.SecondFactor, res.SecondFactorMethod)
			}
			res, err := store.CompleteTwoFactorLogin(t.Context(), res.SessionToken, currentCode(t, secret), false, LoginMetadata{})
			if err != nil {
				t.Fatal(err)
			}
			wantAbout(t, "the kept session", res.ExpiresAt, KeepSignedInLifetime)
			s.exec(`UPDATE admin_sessions SET last_seen_at = now() - interval '2 days'`)
			if _, _, err := store.ResolveSession(t.Context(), res.SessionToken); err != nil {
				t.Errorf("the kept session after two idle days = %v, want it open", err)
			}
		})
	}
}

func TestTheCodeStepStoresNoKeptSessionWhileTheSiteForbidsIt(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)
	s.exec(`UPDATE session_policy SET allow_keep_signed_in = false`)
	res := signInForTest(t, s.store, u, LoginMetadata{})
	keep := true
	if _, err := s.store.CompleteTwoFactorLogin(t.Context(), res.SessionToken, currentCode(t, secret), false, LoginMetadata{KeepSignedInChoice: &keep}); err != nil {
		t.Fatal(err)
	}
	if n := s.count(`SELECT count(*) FROM admin_sessions WHERE keep_signed_in`); n != 0 {
		t.Errorf("%d sessions stored the choice, want none", n)
	}
}
