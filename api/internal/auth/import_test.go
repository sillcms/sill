package auth

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/testdb"
)

func TestImportedWordPressHashUpgradesAtFirstLogin(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "existing@example.test", "Existing", RoleEditor); err != nil {
		t.Fatalf("create existing user: %v", err)
	}

	imported, existing, needsReset, err := store.ImportUsers(ctx, []ImportUser{
		{Email: " WP@Example.test ", Name: "WordPress User", Role: RoleAuthor, PasswordHash: phpassVectorHash},
		{Email: "existing@example.test", Name: "Existing", Role: RoleAdministrator, PasswordHash: phpassVectorHash},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported != 1 || len(existing) != 1 || existing[0] != "existing@example.test" {
		t.Fatalf("import = %d imported, existing %v; want 1 and [existing@example.test]", imported, existing)
	}
	if len(needsReset) != 0 {
		t.Fatalf("needs password reset = %v, want none", needsReset)
	}
	u, err := store.UserByEmail(ctx, "wp@example.test")
	if err != nil {
		t.Fatalf("imported user: %v", err)
	}
	if u.Role != RoleAuthor || u.Name != "WordPress User" {
		t.Fatalf("imported user = %+v", u)
	}

	if _, err := store.Login(ctx, u.Email, "wrong password", LoginMetadata{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password err = %v, want ErrInvalidCredentials", err)
	}
	if _, err := store.Login(ctx, u.Email, phpassVectorPassword, LoginMetadata{}); err != nil {
		t.Fatalf("login with WordPress password: %v", err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored hash: %v", err)
	}
	if !strings.HasPrefix(stored, "$argon2id$") || passwordNeedsRehash(stored) {
		t.Fatalf("stored hash after login = %q, want a current argon2id hash", stored)
	}
	if _, err := store.Login(ctx, u.Email, phpassVectorPassword, LoginMetadata{}); err != nil {
		t.Fatalf("login after upgrade: %v", err)
	}
}

func TestImportUsersWithoutPasswordHashCreatesResetFollowUp(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()

	imported, existing, needsReset, err := store.ImportUsers(ctx, []ImportUser{
		{Email: "passwordless@example.test", Name: "Passwordless", Role: RoleAuthor},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported != 1 || len(existing) != 0 {
		t.Fatalf("import = %d imported, existing %v; want 1 and none", imported, existing)
	}
	if !slices.Equal(needsReset, []string{"passwordless@example.test"}) {
		t.Fatalf("needs password reset = %v", needsReset)
	}
	var hasPassword bool
	if err := pool.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE email = 'passwordless@example.test'`).Scan(&hasPassword); err != nil {
		t.Fatal(err)
	}
	if hasPassword {
		t.Fatal("passwordless import stored a password hash")
	}

	detailed, err := store.ImportUsersDetailed(ctx, []ImportUser{
		{Email: "passwordless@example.test", Name: "Passwordless", Role: RoleAuthor},
	})
	if err != nil {
		t.Fatalf("detailed import of existing user: %v", err)
	}
	if len(detailed) != 1 || !detailed[0].Existing || detailed[0].ID == [16]byte{} {
		t.Fatalf("detailed existing import = %+v, want the existing account id", detailed)
	}
}

func TestImportUsersHighCostBcryptNeedPasswordReset(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()
	cost13 := bcryptTestHashAtCost(13)
	users := []ImportUser{
		{Email: "bare-cost13@example.test", Name: "Bare Cost 13", Role: RoleAuthor, PasswordHash: cost13},
		{Email: "wp-cost13@example.test", Name: "WordPress Cost 13", Role: RoleAuthor, PasswordHash: "$wp" + cost13},
		{Email: "usable@example.test", Name: "Usable", Role: RoleAuthor, PasswordHash: phpassVectorHash},
	}

	imported, existing, needsReset, err := store.ImportUsers(ctx, users)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported != len(users) || len(existing) != 0 {
		t.Fatalf("import = %d imported, existing %v; want %d and none", imported, existing, len(users))
	}
	wantReset := []string{"bare-cost13@example.test", "wp-cost13@example.test"}
	if !slices.Equal(needsReset, wantReset) {
		t.Fatalf("needs password reset = %v, want %v", needsReset, wantReset)
	}
	for _, email := range wantReset {
		var hasPassword bool
		if err := pool.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE email = $1`, email).Scan(&hasPassword); err != nil {
			t.Fatalf("read stored hash for %s: %v", email, err)
		}
		if hasPassword {
			t.Errorf("%s was imported with a password hash, want none", email)
		}
	}
	var usableHasPassword bool
	if err := pool.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE email = 'usable@example.test'`).Scan(&usableHasPassword); err != nil {
		t.Fatalf("read usable stored hash: %v", err)
	}
	if !usableHasPassword {
		t.Error("a cost-capped imported hash was not stored")
	}

	t.Run("failed sign-in fixed cost", func(t *testing.T) {
		sample := recordPasswordWork(t)
		if _, err := store.Login(ctx, "bare-cost13@example.test", "wrong password", LoginMetadata{}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("login err = %v, want ErrInvalidCredentials", err)
		}
		if want := []int{maxBcryptCost}; !slices.Equal(sample.bcryptCosts, want) {
			t.Errorf("bcrypt costs = %v, want %v", sample.bcryptCosts, want)
		}
	})

	token, _, err := store.CreateResetToken(ctx, "bare-cost13@example.test")
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "a reset password"); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	if _, err := store.Login(ctx, "bare-cost13@example.test", "a reset password", LoginMetadata{}); err != nil {
		t.Fatalf("login after reset: %v", err)
	}
}

func TestImportUsersRejectsUnknownHashWithoutWriting(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()

	_, _, _, err := store.ImportUsers(ctx, []ImportUser{
		{Email: "first@example.test", Name: "First", Role: RoleEditor, PasswordHash: phpassVectorHash},
		{Email: "md5@example.test", Name: "Plain MD5", Role: RoleEditor, PasswordHash: "5f4dcc3b5aa765d61d8327deb882cf99"},
	})
	var verr ValidationError
	if !errors.As(err, &verr) || verr.Field != "password_hash" {
		t.Fatalf("err = %v, want a password_hash ValidationError", err)
	}
	if _, err := store.UserByEmail(ctx, "first@example.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("first user after rejected import: err = %v, want ErrNotFound", err)
	}
}
