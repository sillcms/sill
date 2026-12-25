package auth

import (
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

func configureTestTwoFactor(t *testing.T, store *Store) {
	t.Helper()
	if err := store.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
		t.Fatalf("configure two-factor: %v", err)
	}
}

// testPasswordHash is made once: a hash takes longer than the rest of most tests.
var testPasswordHash = sync.OnceValues(func() (string, error) { return hashPassword(keepTestPassword) })

func userWithTestPassword(t *testing.T, pool *pgxpool.Pool, store *Store, email string, role Role) User {
	t.Helper()
	u, err := store.CreateUser(t.Context(), email, "Person", role)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	setTestPassword(t, pool, u.ID)
	return u
}

func setTestPassword(t *testing.T, pool *pgxpool.Pool, user uuid.UUID) {
	t.Helper()
	hash, err := testPasswordHash()
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_hash = $2, password_changed_at = now() WHERE id = $1`, user, hash); err != nil {
		t.Fatalf("set password: %v", err)
	}
}

// openTestSession inserts a session in state, whose token is testToken of its id.
func openTestSession(t *testing.T, pool *pgxpool.Pool, user uuid.UUID, state string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	hash := HashToken(testToken(id))
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, second_factor_state, method)
		VALUES ($1, $2, $3, now() + interval '1 hour', $4, 'password')`, id, user, hash[:], state); err != nil {
		t.Fatalf("open session: %v", err)
	}
	return id
}

func testToken(id uuid.UUID) string {
	return strings.Repeat(strings.ReplaceAll(id.String(), "-", ""), 2)
}

func enrollmentSecret(t *testing.T, enrollment TwoFactorEnrollment) string {
	t.Helper()
	uri, err := url.Parse(enrollment.URI)
	if err != nil {
		t.Fatalf("parse enrollment URI: %v", err)
	}
	secret := uri.Query().Get("secret")
	if secret == "" {
		t.Fatalf("enrollment URI %q has no secret", enrollment.URI)
	}
	return secret
}

func currentCode(t *testing.T, secret string) string {
	t.Helper()
	return codeAt(t, secret, testNow())
}

func nextCode(t *testing.T, secret string) string {
	t.Helper()
	return codeAt(t, secret, testNow().Add(30*time.Second))
}

func codeAt(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := generateTOTPCode(secret, at)
	if err != nil {
		t.Fatalf("generate code: %v", err)
	}
	return code
}

func testNow() time.Time { return time.Now() }

func TestTwoFactorEnrollmentAndLoginVerification(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "totp@example.test", RoleEditor)

	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	if !strings.HasPrefix(enrollment.URI, "otpauth://totp/Test%20CMS:") || len(enrollment.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("enrollment = %+v, want Test CMS URI and %d recovery codes", enrollment, recoveryCodeCount)
	}
	var storedSecret, storedCodes string
	if err := pool.QueryRow(ctx, `SELECT secret_ciphertext, recovery_code_hashes::text FROM user_totp WHERE user_id = $1`, u.ID).Scan(&storedSecret, &storedCodes); err != nil {
		t.Fatalf("read enrollment row: %v", err)
	}
	secret := enrollmentSecret(t, enrollment)
	if strings.Contains(storedSecret, secret) {
		t.Fatal("database stores the plaintext TOTP secret")
	}
	if strings.Contains(storedCodes, enrollment.RecoveryCodes[0]) {
		t.Fatal("database stores a plaintext recovery code")
	}
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), "000000"); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("wrong enrollment code err = %v, want ErrInvalidTwoFactorCode", err)
	}
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, secret)); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}
	status, err := store.TwoFactorStatus(ctx, u.ID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !status.Enabled || status.RecoveryCodesRemaining != recoveryCodeCount {
		t.Fatalf("status = %+v, want enabled with %d codes", status, recoveryCodeCount)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	if pending.SecondFactor != SecondFactorVerification || pending.SessionToken == "" {
		t.Fatalf("login outcome = %+v, want pending verification", pending)
	}
	if _, _, err := store.ResolveSession(ctx, pending.SessionToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("pending session resolves err = %v, want ErrInvalidToken", err)
	}
	if _, _, err := store.ResolvePendingSecondFactor(ctx, pending.SessionToken); err != nil {
		t.Fatalf("resolve pending session: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, "000000", false, LoginMetadata{}); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("wrong sign-in code err = %v, want ErrInvalidTwoFactorCode", err)
	}
	completed, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, nextCode(t, secret), false, LoginMetadata{})
	if err != nil {
		t.Fatalf("complete sign-in: %v", err)
	}
	if completed.SessionToken == "" || completed.SessionToken == pending.SessionToken {
		t.Fatal("completion did not rotate the pending session token")
	}
	if _, _, err := store.ResolveSession(ctx, pending.SessionToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("spent pending token err = %v, want ErrInvalidToken", err)
	}
	if _, _, err := store.ResolveSession(ctx, completed.SessionToken); err != nil {
		t.Fatalf("verified session does not resolve: %v", err)
	}

	history, err := store.ListLoginHistory(ctx, u.ID, LoginHistoryFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("login history: %v", err)
	}
	var failedTOTP, succeededTOTP bool
	for _, entry := range history {
		failedTOTP = failedTOTP || (!entry.Success && entry.Method == "totp")
		succeededTOTP = succeededTOTP || (entry.Success && entry.Method == "totp")
	}
	if !failedTOTP || !succeededTOTP {
		t.Fatalf("history = %+v, want failed and successful totp entries", history)
	}
}

func TestTOTPCodeCannotBeReplayed(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "replay@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	secret := enrollmentSecret(t, enrollment)
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, secret)); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}

	code := nextCode(t, secret)
	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("first login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, code, false, LoginMetadata{}); err != nil {
		t.Fatalf("first use of code: %v", err)
	}

	pending, err = store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("second login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, code, false, LoginMetadata{}); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("replayed code err = %v, want ErrInvalidTwoFactorCode", err)
	}
	history, err := store.ListLoginHistory(ctx, u.ID, LoginHistoryFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("login history: %v", err)
	}
	var replayFailure bool
	for _, entry := range history {
		replayFailure = replayFailure || (!entry.Success && entry.Method == "totp")
	}
	if !replayFailure {
		t.Fatalf("history = %+v, want the replay recorded as a failed totp attempt", history)
	}
}

func TestTOTPCodeUsedForEnrollmentCannotBeReplayedAtSignIn(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "enrollment-replay@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	secret := enrollmentSecret(t, enrollment)
	code := currentCode(t, secret)
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), code); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, code, false, LoginMetadata{}); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("replayed enrollment code err = %v, want ErrInvalidTwoFactorCode", err)
	}
}

func TestRecoveryCodeCompletesLoginOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "recovery@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, enrollmentSecret(t, enrollment))); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	completed, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatalf("recovery sign-in: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, completed.SessionToken); err != nil {
		t.Fatalf("verified recovery session: %v", err)
	}
	status, err := store.TwoFactorStatus(ctx, u.ID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.RecoveryCodesRemaining != recoveryCodeCount-1 {
		t.Fatalf("remaining codes = %d, want %d", status.RecoveryCodesRemaining, recoveryCodeCount-1)
	}

	pending, err = store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("second login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{}); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("reused recovery code err = %v, want ErrInvalidTwoFactorCode", err)
	}
	history, err := store.ListLoginHistory(ctx, u.ID, LoginHistoryFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("login history: %v", err)
	}
	var success, failure bool
	for _, entry := range history {
		success = success || (entry.Success && entry.Method == "recovery_code")
		failure = failure || (!entry.Success && entry.Method == "recovery_code")
	}
	if !success || !failure {
		t.Fatalf("history = %+v, want recovery success and reuse failure", history)
	}
}

func TestTwoFactorPolicyRequiresEnrollmentAndBlocksDisable(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	policy, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor, RoleEditor, RoleAuthor}})
	if err != nil {
		t.Fatalf("put policy: %v", err)
	}
	if len(policy.RequiredRoles) != 2 {
		t.Fatalf("required roles = %+v, want duplicates removed", policy.RequiredRoles)
	}
	if _, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{RequiredRoles: []Role{"owner"}}); err == nil {
		t.Fatal("invalid role accepted")
	}

	u := userWithTestPassword(t, pool, store, "required@example.test", RoleEditor)
	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	if pending.SecondFactor != SecondFactorEnrollment {
		t.Fatalf("login outcome = %+v, want pending enrollment", pending)
	}
	if _, _, err := store.ResolveSession(ctx, pending.SessionToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("pending enrollment resolves err = %v, want ErrInvalidToken", err)
	}
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start required enrollment: %v", err)
	}
	completed, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, currentCode(t, enrollmentSecret(t, enrollment)), false, LoginMetadata{})
	if err != nil {
		t.Fatalf("complete required enrollment: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, completed.SessionToken); err != nil {
		t.Fatalf("verified session after enrollment: %v", err)
	}
	status, err := store.TwoFactorStatus(ctx, u.ID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !status.Enabled || !status.Required {
		t.Fatalf("status = %+v, want enabled and required", status)
	}
	if err := store.DisableTwoFactor(ctx, u.ID, uuid.Nil); err == nil {
		t.Fatal("required two-factor enrollment could be disabled")
	}
	if _, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{}); err != nil {
		t.Fatalf("clear policy: %v", err)
	}
	if err := store.DisableTwoFactor(ctx, u.ID, uuid.Nil); err != nil {
		t.Fatalf("disable after clearing policy: %v", err)
	}
}

func TestLegacySealedTOTPSecretFailsUntilResealed(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "legacy-key@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	secret := enrollmentSecret(t, enrollment)
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, secret)); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}
	other := userWithTestPassword(t, pool, store, "other-key@example.test", RoleEditor)
	if _, err := store.StartTwoFactorEnrollment(ctx, other.ID); err != nil {
		t.Fatalf("start other enrollment: %v", err)
	}
	legacy := sealWithLegacyKey(t, "test-only two-factor key", secret)
	if _, err := pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $2 WHERE user_id = $1`, u.ID, legacy); err != nil {
		t.Fatalf("store legacy ciphertext: %v", err)
	}
	foreign := sealWithLegacyKey(t, "a key this server never had", "JBSWY3DPEHPK3PXP")
	if _, err := pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $2 WHERE user_id = $1`, other.ID, foreign); err != nil {
		t.Fatalf("store foreign ciphertext: %v", err)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, nextCode(t, secret), false, LoginMetadata{}); !errors.Is(err, ErrTwoFactorKeyChanged) {
		t.Fatalf("code for a legacy-sealed secret: %v; want ErrTwoFactorKeyChanged", err)
	}

	resealed, unreadable, err := store.ResealLegacyTwoFactorSecrets(ctx)
	if err != nil || resealed != 1 || unreadable != 1 {
		t.Fatalf("ResealLegacyTwoFactorSecrets = %d, %d, %v; want 1 re-sealed, 1 unreadable", resealed, unreadable, err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if plain, err := store.totpCipher.decrypt(stored); err != nil || plain != secret {
		t.Fatalf("re-sealed secret: %v; want it opened under the current key", err)
	}
	var otherStored string
	if err := pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, other.ID).Scan(&otherStored); err != nil {
		t.Fatalf("read other ciphertext: %v", err)
	}
	if otherStored != foreign {
		t.Fatal("re-seal changed a row neither key opens")
	}
	if resealed, _, err := store.ResealLegacyTwoFactorSecrets(ctx); err != nil || resealed != 0 {
		t.Fatalf("second ResealLegacyTwoFactorSecrets re-sealed %d, %v; want 0", resealed, err)
	}

	pending, err = store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step after re-seal: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, nextCode(t, secret), false, LoginMetadata{}); err != nil {
		t.Fatalf("code after re-seal: %v", err)
	}
}

func enrolledUser(t *testing.T, pool *pgxpool.Pool, store *Store, email string, role Role) (User, TwoFactorEnrollment) {
	t.Helper()
	u := userWithTestPassword(t, pool, store, email, role)
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	if err := store.CompleteTwoFactorEnrollment(t.Context(), u.ID, openTestSession(t, pool, u.ID, "verified"), currentCode(t, enrollmentSecret(t, enrollment))); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}
	return u, enrollment
}

func storeCiphertext(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, ciphertext string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET secret_ciphertext = $2 WHERE user_id = $1`, userID, ciphertext); err != nil {
		t.Fatalf("store ciphertext: %v", err)
	}
}

func TestUnreadableTwoFactorResetThenEnrollAndSignIn(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	if _, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor}}); err != nil {
		t.Fatalf("put policy: %v", err)
	}
	u, enrollment := enrolledUser(t, pool, store, "unreadable@example.test", RoleEditor)
	unreadable := func() bool {
		t.Helper()
		list, _, err := store.ListDirectory(ctx, UserFilter{Limit: 50})
		if err != nil || len(list) != 1 {
			t.Fatalf("directory = %+v, %v; want one user", list, err)
		}
		return list[0].TwoFactorUnreadable
	}

	if err := store.ResetUnreadableTwoFactor(ctx, u.ID, uuid.Nil); !errors.Is(err, ErrTwoFactorReadable) || unreadable() {
		t.Fatalf("reset of a working setup err = %v, unreadable = %v; want ErrTwoFactorReadable, false", err, unreadable())
	}
	storeCiphertext(t, pool, u.ID, sealWithLegacyKey(t, "test-only two-factor key", enrollmentSecret(t, enrollment)))
	if err := store.ResetUnreadableTwoFactor(ctx, u.ID, uuid.Nil); !errors.Is(err, ErrTwoFactorReadable) || unreadable() {
		t.Fatalf("reset of a legacy-sealed setup err = %v, unreadable = %v; want ErrTwoFactorReadable, false", err, unreadable())
	}

	storeCiphertext(t, pool, u.ID, sealWithLegacyKey(t, "a key this server never had", enrollmentSecret(t, enrollment)))
	if _, err := store.StartTwoFactorEnrollment(ctx, u.ID); !errors.Is(err, ErrTwoFactorAlreadyOn) {
		t.Fatalf("enroll over an unreadable setup err = %v, want ErrTwoFactorAlreadyOn", err)
	}
	if !unreadable() {
		t.Fatal("the directory does not mark the unreadable setup")
	}
	if err := store.ResetUnreadableTwoFactor(ctx, u.ID, uuid.Nil); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if err := store.ResetUnreadableTwoFactor(ctx, u.ID, uuid.Nil); !errors.Is(err, ErrTwoFactorNotEnabled) {
		t.Fatalf("second reset err = %v, want ErrTwoFactorNotEnabled", err)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil || pending.SecondFactor != SecondFactorEnrollment {
		t.Fatalf("login after reset = %+v, %v; want pending enrollment", pending, err)
	}
	again, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("enroll again: %v", err)
	}
	secret := enrollmentSecret(t, again)
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, currentCode(t, secret), false, LoginMetadata{}); err != nil {
		t.Fatalf("finish enrollment sign-in: %v", err)
	}
	pending, err = store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil || pending.SecondFactor != SecondFactorVerification {
		t.Fatalf("next login = %+v, %v; want pending verification", pending, err)
	}
	done, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, nextCode(t, secret), false, LoginMetadata{})
	if err != nil {
		t.Fatalf("sign in with the new authenticator: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, done.SessionToken); err != nil {
		t.Fatalf("session after the new sign-in: %v", err)
	}
}

func TestRecoveryCodeWorksForALegacySealedSecret(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u, enrollment := enrolledUser(t, pool, store, "legacy-recovery@example.test", RoleEditor)
	storeCiphertext(t, pool, u.ID, sealWithLegacyKey(t, "test-only two-factor key", enrollmentSecret(t, enrollment)))

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	done, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, enrollment.RecoveryCodes[0], true, LoginMetadata{})
	if err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, done.SessionToken); err != nil {
		t.Fatalf("session after the recovery code: %v", err)
	}
}
