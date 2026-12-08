package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

const testPassword = "correct horse battery"

func login(store *auth.Store, ctx context.Context, email, password string) (string, auth.User, error) {
	token, u, _, err := store.Login(ctx, email, password, auth.LoginMetadata{})
	return token, u, err
}

func userWithPassword(t *testing.T, ctx context.Context, store *auth.Store) auth.User {
	t.Helper()
	u, err := store.CreateUser(ctx, "person@example.test", "Person", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, testPassword); err != nil {
		t.Fatalf("set password: %v", err)
	}
	return u
}

func TestLoginChecksPassword(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)

	if _, _, err := login(store, ctx, u.Email, "wrong password!!"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong password err = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := login(store, ctx, "nobody@example.test", testPassword); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("unknown email err = %v, want ErrInvalidCredentials", err)
	}
	sessionID, got, err := login(store, ctx, " PERSON@example.test ", testPassword)
	if err != nil || got.ID != u.ID {
		t.Fatalf("login = %v %v, want user %s", got.ID, err, u.ID)
	}
	resolved, _, err := store.ResolveSession(ctx, sessionID)
	if err != nil || resolved.ID != u.ID {
		t.Fatalf("resolve session = %v, %v", resolved, err)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE token_hash = $1`, []byte(sessionID)).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("plaintext session id found in table (%d, %v)", stored, err)
	}
}

func TestUserWithoutPasswordCannotLogIn(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "nopass@example.test", "No Pass", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, _, err := login(store, ctx, u.Email, ""); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("login without password err = %v, want ErrInvalidCredentials", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	for name, query := range map[string]string{
		"absolute": `UPDATE admin_sessions SET expires_at = now() - interval '1 second'`,
		"idle":     `UPDATE admin_sessions SET last_seen_at = now() - interval '3 hours'`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			u := userWithPassword(t, ctx, store)
			sessionID, _, err := login(store, ctx, u.Email, testPassword)
			if err != nil {
				t.Fatalf("login: %v", err)
			}
			expire(t, ctx, pool, query)
			if _, _, err := store.ResolveSession(ctx, sessionID); !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("expired session err = %v, want ErrInvalidToken", err)
			}
		})
	}
}

func expire(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) {
	t.Helper()
	if _, err := pool.Exec(ctx, query); err != nil {
		t.Fatalf("expire: %v", err)
	}
}

func TestResetTokenIsSingleUseAndEndsSessions(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	sessionID, _, err := login(store, ctx, u.Email, testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := store.ResetPassword(ctx, token, "a brand new password"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "another new password"); !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Fatalf("second use err = %v, want ErrInvalidResetToken", err)
	}
	if _, _, err := store.ResolveSession(ctx, sessionID); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("session after reset err = %v, want ErrInvalidToken", err)
	}
	if _, _, err := login(store, ctx, u.Email, "a brand new password"); err != nil {
		t.Fatalf("login with new password: %v", err)
	}
}

func TestResetTokenExpires(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "late@example.test", "Late", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(ctx, u.Email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	expire(t, ctx, pool, `UPDATE password_reset_tokens SET expires_at = now() - interval '1 second'`)
	if err := store.ResetPassword(ctx, token, "a brand new password"); !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Fatalf("expired token err = %v, want ErrInvalidResetToken", err)
	}
}

func TestRateLimiter(t *testing.T) {
	l := auth.NewRateLimiter(2, time.Hour)
	for i := range 2 {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if ok, wait := l.Allow("k"); ok || wait <= 0 {
		t.Fatalf("third attempt = %v %v, want refused with a wait", ok, wait)
	}
	if ok, _ := l.Allow("other"); !ok {
		t.Fatal("other key refused")
	}
	l.Reset("k")
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("attempt after reset refused")
	}
}
