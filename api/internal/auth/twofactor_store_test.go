package auth

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

func configureTestTwoFactor(t *testing.T, store *Store) {
	t.Helper()
	if err := store.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
		t.Fatalf("configure two-factor: %v", err)
	}
}

func userWithTestPassword(t *testing.T, pool *pgxpool.Pool, store *Store, email string, role Role) User {
	t.Helper()
	u, err := store.CreateUser(t.Context(), email, "Person", role)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(t.Context(), token, "correct horse battery"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	return u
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
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, "000000"); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("wrong enrollment code err = %v, want ErrInvalidTwoFactorCode", err)
	}
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, currentCode(t, secret)); err != nil {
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

	history, err := store.ListLoginHistory(ctx, u.ID, 50, 0)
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
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, currentCode(t, secret)); err != nil {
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
	history, err := store.ListLoginHistory(ctx, u.ID, 50, 0)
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
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, code); err != nil {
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
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, currentCode(t, enrollmentSecret(t, enrollment))); err != nil {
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
	history, err := store.ListLoginHistory(ctx, u.ID, 50, 0)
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
	policy, err := store.PutTwoFactorPolicy(ctx, []Role{RoleEditor, RoleEditor, RoleAuthor})
	if err != nil {
		t.Fatalf("put policy: %v", err)
	}
	if len(policy.RequiredRoles) != 2 {
		t.Fatalf("required roles = %+v, want duplicates removed", policy.RequiredRoles)
	}
	if _, err := store.PutTwoFactorPolicy(ctx, []Role{"owner"}); err == nil {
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
	if err := store.DisableTwoFactor(ctx, u.ID); err == nil {
		t.Fatal("required two-factor enrollment could be disabled")
	}
	if _, err := store.PutTwoFactorPolicy(ctx, nil); err != nil {
		t.Fatalf("clear policy: %v", err)
	}
	if err := store.DisableTwoFactor(ctx, u.ID); err != nil {
		t.Fatalf("disable after clearing policy: %v", err)
	}
}

func TestLegacySealedTOTPSecretOpensAndIsResealed(t *testing.T) {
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
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, currentCode(t, secret)); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}
	legacy := sealWithLegacyKey(t, "test-only two-factor key", secret)
	if _, err := pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $2 WHERE user_id = $1`, u.ID, legacy); err != nil {
		t.Fatalf("store legacy ciphertext: %v", err)
	}

	pending, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
	if err != nil {
		t.Fatalf("login first step: %v", err)
	}
	if _, err := store.CompleteTwoFactorLogin(ctx, pending.SessionToken, nextCode(t, secret), false, LoginMetadata{}); err != nil {
		t.Fatalf("code for a legacy-sealed secret: %v", err)
	}

	var stored string
	if err := pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if stored == legacy {
		t.Fatal("secret still sealed under the legacy key after use")
	}
	plain, stale, err := store.totpCipher.decrypt(stored)
	if err != nil || stale || plain != secret {
		t.Fatalf("re-sealed secret: stale %v, %v; want it opened under the current key", stale, err)
	}
}

func TestLegacyResealLostRaceStillAcceptsUnusedCode(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	ctx := t.Context()
	u := userWithTestPassword(t, pool, store, "legacy-race@example.test", RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(ctx, u.ID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	secret := enrollmentSecret(t, enrollment)
	if err := store.CompleteTwoFactorEnrollment(ctx, u.ID, currentCode(t, secret)); err != nil {
		t.Fatalf("complete enrollment: %v", err)
	}
	// Clearing last_used_step leaves the previous and next steps unused, so
	// both verifications below can succeed.
	legacy := sealWithLegacyKey(t, "test-only two-factor key", secret)
	if _, err := pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $2, last_used_step = NULL
		WHERE user_id = $1`, u.ID, legacy); err != nil {
		t.Fatalf("store legacy ciphertext: %v", err)
	}

	// The loser reads the legacy row, then the winner re-seals it before the
	// loser's re-seal compare-and-set runs.
	loser, err := store.totpRecord(ctx, u.ID)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	previous := codeAt(t, secret, testNow().Add(-30*time.Second))
	if err := store.ConsumeTwoFactorCode(ctx, u.ID, previous, LoginMetadata{}); err != nil {
		t.Fatalf("winning verification: %v", err)
	}
	if _, err := store.checkTOTPCode(ctx, u.ID, loser, nextCode(t, secret)); err != nil {
		t.Fatalf("losing verification: %v", err)
	}

	var stored string
	if err := pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if stored == legacy {
		t.Fatal("winning verification did not re-seal the secret")
	}
	if loser.secretCiphertext != stored {
		t.Fatal("losing verification kept the legacy ciphertext; its compare-and-set can never match")
	}
	res, err := pool.Exec(ctx, `UPDATE user_totp SET last_used_step = last_used_step + 1
		WHERE user_id = $1 AND enabled AND secret_ciphertext = $2`, u.ID, loser.secretCiphertext)
	if err != nil {
		t.Fatalf("compare-and-set: %v", err)
	}
	if res.RowsAffected() != 1 {
		t.Fatalf("compare-and-set matched %d rows, want 1", res.RowsAffected())
	}
}
