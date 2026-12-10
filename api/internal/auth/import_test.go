package auth

import (
	"errors"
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

	imported, existing, err := store.ImportUsers(ctx, []ImportUser{
		{Email: " WP@Example.test ", Name: "WordPress User", Role: RoleAuthor, PasswordHash: phpassVectorHash},
		{Email: "existing@example.test", Name: "Existing", Role: RoleAdministrator, PasswordHash: phpassVectorHash},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported != 1 || len(existing) != 1 || existing[0] != "existing@example.test" {
		t.Fatalf("import = %d imported, existing %v; want 1 and [existing@example.test]", imported, existing)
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

func TestImportUsersRejectsUnknownHashWithoutWriting(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()

	_, _, err := store.ImportUsers(ctx, []ImportUser{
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
