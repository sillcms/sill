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
				if tt.has(p) {
					step = SecondFactorVerification
				}
				if res := signInForTest(t, tt.store, users[p.name], LoginMetadata{}); res.SecondFactor != step {
					t.Errorf("%s: sign-in after the deadline needs %q, want %q", p.name, res.SecondFactor, step)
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
		set          func(s trustSite) User
		stays, setUp string
	}{
		{"the app", passkeyOnly, func(s trustSite) User { u, _ := s.person(RoleEditor); return u }, SecondStepApp, SecondStepPasskey},
		{"the passkey", appOnly, func(s trustSite) User {
			u := userWithTestPassword(s.T, s.pool, s.store, "passkey@example.test", RoleEditor)
			s.addPasskey(u.ID)
			return u
		}, SecondStepPasskey, SecondStepApp},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTrustSite(t)
			u := tt.set(s)
			late := userWithTestPassword(t, s.pool, s.store, "late@example.test", RoleEditor)
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
			passTwoStepTime(t, s.pool, 100*day)
			if res := signInForTest(t, s.store, u, LoginMetadata{}); res.SecondFactor != SecondFactorVerification || res.SecondFactorMethod != tt.stays {
				t.Fatalf("before the change = %q with %q, want %s", res.SecondFactor, res.SecondFactorMethod, tt.stays)
			}

			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.methods})
			res := signInForTest(t, s.store, u, kept)
			if res.SecondFactor != "" {
				t.Fatalf("right after the change sign-in needs %q, want the password alone", res.SecondFactor)
			}
			wantAbout(t, "that session", res.ExpiresAt, 14*day)
			profile, err := s.store.Profile(t.Context(), u.ID)
			if err != nil || profile.TwoFactorDeadline == nil {
				t.Fatalf("deadline = %v, %v; want 14 days from now", profile.TwoFactorDeadline, err)
			}
			wantAbout(t, "the time to set another one up", *profile.TwoFactorDeadline, 14*day)
			// Someone who never had one gets no new days.
			if res := signInForTest(t, s.store, late, LoginMetadata{}); res.SecondFactor != SecondFactorEnrollment {
				t.Errorf("somebody who set nothing up in 100 days needs %q, want set-up", res.SecondFactor)
			}

			passTwoStepTime(t, s.pool, 10*day)
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: tt.methods})
			passTwoStepTime(t, s.pool, 5*day)
			if sessionOpen(t, s.store, res.SessionToken) {
				t.Error("the session outlived the days")
			}
			if res := signInForTest(t, s.store, u, LoginMetadata{}); res.SecondFactor != SecondFactorEnrollment || res.SecondFactorMethod != tt.setUp {
				t.Errorf("after 15 days, with a save on day 10 = %q with %q, want set-up of %s", res.SecondFactor, res.SecondFactorMethod, tt.setUp)
			}
			s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: bothMethods})
			if res := signInForTest(t, s.store, u, LoginMetadata{}); res.SecondFactor != SecondFactorVerification {
				t.Errorf("with the method back = %q, want the second step", res.SecondFactor)
			}
		})
	}
}

// A session from before the change is no longer one with a second step.
func TestAKeptSessionOfAMethodThatStoppedCounting(t *testing.T) {
	s := newTrustSite(t)
	s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, GraceDays: new(14)})
	u, _ := s.person(RoleEditor)
	passTwoStepTime(t, s.pool, 100*day)
	for _, method := range []string{"totp", "recovery_code", "trusted_browser"} {
		res := signInForTest(t, s.store, u, kept)
		hash := HashToken(res.SessionToken)
		s.exec(`UPDATE admin_sessions SET second_factor_state = 'verified', method = $2, expires_at = now() + interval '90 days' WHERE token_hash = $1`, hash[:], method)
		ageSession(t, s.pool, res.SessionToken, 3*day, 2*day)
		if !sessionOpen(t, s.store, res.SessionToken) {
			t.Fatalf("%s: the kept session is closed while its method counts", method)
		}
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: passkeyOnly})
		if !sessionOpen(t, s.store, res.SessionToken) {
			t.Errorf("%s: the kept session ended at once", method)
		}
		s.exec(`UPDATE two_factor_policy SET app_off_since = now() - interval '15 days'`)
		ageSession(t, s.pool, res.SessionToken, 20*day, 2*day)
		if sessionOpen(t, s.store, res.SessionToken) {
			t.Errorf("%s: the kept session outlived the days", method)
		}
		s.save(TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}, AllowedMethods: bothMethods})
	}
}

func TestACodeCountsOnlyWhileItsMethodDoes(t *testing.T) {
	s := newTrustSite(t)
	u, enrollment := enrolledUser(t, s.pool, s.store, "codes@example.test", RoleEditor)
	secret := enrollmentSecret(t, enrollment)
	finish := func(pending, code string, recovery bool) error {
		_, err := s.store.CompleteTwoFactorLogin(t.Context(), pending, code, recovery, LoginMetadata{TrustBrowser: true})
		return err
	}
	early := s.pending(u).SessionToken
	s.save(TwoFactorPolicyInput{AllowedMethods: passkeyOnly})
	if err := finish(early, currentCode(t, secret), false); !errors.Is(err, ErrSecondStepNotCounted) {
		t.Errorf("a code after the app stopped counting = %v, want ErrSecondStepNotCounted", err)
	}
	if err := finish(early, enrollment.RecoveryCodes[0], true); !errors.Is(err, ErrSecondStepNotCounted) {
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
	if err := finish(res.SessionToken, enrollment.RecoveryCodes[0], true); err != nil {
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
