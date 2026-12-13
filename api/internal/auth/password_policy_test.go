package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gocms/api/internal/auth"
)

type fakeBreachChecker struct {
	count int
	err   error
	calls int
}

func (f *fakeBreachChecker) Breaches(context.Context, string) (int, error) {
	f.calls++
	return f.count, f.err
}

func validationError(err error) (auth.ValidationError, bool) {
	v, ok := errors.AsType[auth.ValidationError](err)
	return v, ok
}

func TestPasswordPolicyValidationAndMinimumLength(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	policy, err := store.GetPasswordPolicy(ctx)
	if err != nil {
		t.Fatalf("get default policy: %v", err)
	}
	if policy.MinLength != auth.DefaultPasswordMinLength || policy.BreachCheck {
		t.Fatalf("default policy = %+v, want min length %d without breach checking", policy, auth.DefaultPasswordMinLength)
	}
	for _, minLength := range []int{7, 129} {
		if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: minLength}); err == nil {
			t.Errorf("min length %d accepted", minLength)
		}
	}
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 8, BreachCheck: false}); err != nil {
		t.Fatalf("put min length 8: %v", err)
	}
	u, err := store.CreateUser(ctx, "policy@example.test", "Policy", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "12345678"); err != nil {
		t.Fatalf("eight-character password refused after lowering the minimum: %v", err)
	}
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 16, BreachCheck: false}); err != nil {
		t.Fatalf("put min length 16: %v", err)
	}
	token, _, err = store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("second reset token: %v", err)
	}
	err = store.ResetPassword(ctx, token, "123456789012")
	if v, ok := validationError(err); !ok || v.Field != "password" {
		t.Fatalf("twelve-character password err = %v, want a password validation error", err)
	}
	err = store.ResetPassword(ctx, token, strings.Repeat("x", 129))
	if v, ok := validationError(err); !ok || v.Field != "password" {
		t.Fatalf("129-character password err = %v, want a password validation error", err)
	}
}

func TestBreachedPasswordIsRefusedWithoutSpendingToken(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	checker := &fakeBreachChecker{count: 3}
	store.SetPasswordBreachChecker(checker)
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 12, BreachCheck: true}); err != nil {
		t.Fatalf("enable breach check: %v", err)
	}
	u, err := store.CreateUser(ctx, "breached@example.test", "Breached", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	err = store.ResetPassword(ctx, token, "a breached password")
	if v, ok := validationError(err); !ok || v.Msg != "password appears in a known data breach" {
		t.Fatalf("breached password err = %v, want the breach validation error", err)
	}
	if checker.calls != 1 {
		t.Fatalf("breach checker calls = %d, want 1", checker.calls)
	}
	checker.count = 0
	if err := store.ResetPassword(ctx, token, "a clean password"); err != nil {
		t.Fatalf("same token after a refused password: %v", err)
	}
}

func TestBreachCheckFailureRefusesReset(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	wantErr := errors.New("corpus unavailable")
	store.SetPasswordBreachChecker(&fakeBreachChecker{err: wantErr})
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 12, BreachCheck: true}); err != nil {
		t.Fatalf("enable breach check: %v", err)
	}
	u, err := store.CreateUser(ctx, "unavailable@example.test", "Unavailable", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "a clean password"); !errors.Is(err, wantErr) {
		t.Fatalf("breach check failure err = %v, want the checker error", err)
	}
	if _, _, err := login(store, ctx, u.Email, "a clean password"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("login after failed check err = %v, want ErrInvalidCredentials", err)
	}
}

func TestInvalidResetTokenDoesNotReachBreachChecker(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	checker := &fakeBreachChecker{}
	store.SetPasswordBreachChecker(checker)
	if _, err := store.PutPasswordPolicy(ctx, auth.PasswordPolicyInput{MinLength: 12, BreachCheck: true}); err != nil {
		t.Fatalf("enable breach check: %v", err)
	}
	for name, token := range map[string]string{
		"malformed": "not a reset token",
		"unknown":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	} {
		if err := store.ResetPassword(ctx, token, "a clean password"); !errors.Is(err, auth.ErrInvalidResetToken) {
			t.Fatalf("%s token err = %v, want ErrInvalidResetToken", name, err)
		}
	}
	if checker.calls != 0 {
		t.Fatalf("breach checker calls for an unknown token = %d, want 0", checker.calls)
	}
}
