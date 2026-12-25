package auth_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"

	"gocms/api/internal/auth"
)

const testPassword = "correct horse battery"

func login(store *auth.Store, ctx context.Context, email, password string) (string, auth.User, error) {
	result, err := store.Login(ctx, email, password, auth.LoginMetadata{})
	return result.SessionToken, result.User, err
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

func argon2HashForTest(password string, timeCost, memory uint32, threads uint8) string {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, 32)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		memory, timeCost, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key))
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

func TestLoginUpgradesBcryptPassword(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "legacy@example.test", "Legacy", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	legacy, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash legacy password: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, string(legacy)); err != nil {
		t.Fatalf("store legacy hash: %v", err)
	}

	if _, _, err := login(store, ctx, u.Email, "wrong password!!"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong legacy password err = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := login(store, ctx, u.Email, testPassword); err != nil {
		t.Fatalf("login with legacy bcrypt password: %v", err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read upgraded hash: %v", err)
	}
	if strings.HasPrefix(stored, "$2") {
		t.Fatal("successful login left the bcrypt hash in place")
	}
	if !strings.HasPrefix(stored, "$argon2id$v=19$m=65536,t=1,p=4$") {
		t.Fatalf("upgraded hash = %q, want a current-parameter argon2id PHC string", stored)
	}
	if _, _, err := login(store, ctx, u.Email, testPassword); err != nil {
		t.Fatalf("login with upgraded hash: %v", err)
	}
}

func TestLoginUpgradesWeakerArgon2idParameters(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "weak-argon@example.test", "Weak Argon", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	weak := argon2HashForTest(testPassword, 2, 1024, 1)
	if _, err := pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, weak); err != nil {
		t.Fatalf("store weak argon2id hash: %v", err)
	}

	if _, _, err := login(store, ctx, u.Email, testPassword); err != nil {
		t.Fatalf("login with weak-parameter argon2id password: %v", err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read upgraded hash: %v", err)
	}
	if stored == weak || !strings.HasPrefix(stored, "$argon2id$v=19$m=65536,t=1,p=4$") {
		t.Fatalf("stored hash = %q, want an upgrade to current parameters", stored)
	}
	if _, _, err := login(store, ctx, u.Email, testPassword); err != nil {
		t.Fatalf("login with parameter-upgraded hash: %v", err)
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

func TestDeviceLabel(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":                   "Chrome on macOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                        "Firefox on Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": "Safari on iOS",
		"curl/8.7.1":             "curl",
		"Bun/1.3.14":             "Bun",
		"Wget/1.21.4":            "Wget",
		"node":                   "Node.js",
		"undici":                 "Node.js",
		"python-requests/2.32.3": "Python requests",
		"Go-http-client/2.0":     "Go HTTP client",
		"PostmanRuntime/7.43.0":  "Postman",
		"":                       "Unknown device",
		"SomeUnusualAgent":       "Browser on unknown system",
	}
	for ua, want := range cases {
		if got := auth.DeviceLabel(ua); got != want {
			t.Errorf("DeviceLabel(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestActiveSessionUserFollowsTheSession(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	open := func() uuid.UUID {
		t.Helper()
		token, _, err := login(store, ctx, u.Email, testPassword)
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		_, sess, err := store.ResolveSession(ctx, token)
		if err != nil {
			t.Fatalf("resolve session: %v", err)
		}
		return sess.ID
	}

	id := open()
	expire(t, ctx, pool, `UPDATE admin_sessions SET last_seen_at = now() - interval '5 minutes'`)
	var before, after time.Time
	read := func(at *time.Time) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT last_seen_at FROM admin_sessions WHERE id = $1`, id).Scan(at); err != nil {
			t.Fatalf("read last_seen_at: %v", err)
		}
	}
	read(&before)
	got, err := store.ActiveSessionUser(ctx, id)
	if err != nil || got.ID != u.ID || got.Role != u.Role {
		t.Fatalf("ActiveSessionUser = %+v, %v, want the signed-in user", got, err)
	}
	if read(&after); !after.Equal(before) {
		t.Fatalf("last_seen_at moved from %v to %v; a stream check is not activity", before, after)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET role = 'author' WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.ActiveSessionUser(ctx, id); err != nil || got.Role != auth.RoleAuthor {
		t.Fatalf("after a role change = %+v, %v, want the new role", got, err)
	}

	for name, query := range map[string]string{
		"expired":                 `UPDATE admin_sessions SET expires_at = now() - interval '1 second'`,
		"idle":                    `UPDATE admin_sessions SET last_seen_at = now() - interval '400 days'`,
		"waiting for second step": `UPDATE admin_sessions SET second_factor_state = 'pending_verification'`,
		"revoked":                 `DELETE FROM admin_sessions`,
	} {
		t.Run(name, func(t *testing.T) {
			id := open()
			if _, err := store.ActiveSessionUser(ctx, id); err != nil {
				t.Fatalf("open session: %v", err)
			}
			expire(t, ctx, pool, query)
			if u, err := store.ActiveSessionUser(ctx, id); !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("ActiveSessionUser = %+v, %v, want ErrInvalidToken", u, err)
			}
		})
	}
}

func TestExtendSession(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	token, _, err := login(store, ctx, u.Email, testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	_, sess, err := store.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := store.PutSessionPolicy(ctx, 360, 3600, nil); err != nil {
		t.Fatalf("policy: %v", err)
	}
	// Seen 30 seconds ago: ResolveSession would not move last_seen_at yet.
	expire(t, ctx, pool, `UPDATE admin_sessions SET last_seen_at = now() - interval '30 seconds'`)
	before := time.Now()
	ends, err := store.ExtendSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("extend: %v", err)
	}
	if want := before.Add(6 * time.Minute); ends.Before(want.Add(-2*time.Second)) || ends.After(want.Add(2*time.Second)) {
		t.Fatalf("ends = %v, want about %v", ends, want)
	}

	// Near its absolute lifetime, the session ends then, not after the idle time.
	expire(t, ctx, pool, `UPDATE admin_sessions SET created_at = now() - interval '58 minutes'`)
	ends, err = store.ExtendSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("extend near absolute: %v", err)
	}
	if left := time.Until(ends); left > 2*time.Minute+2*time.Second || left < 2*time.Minute-2*time.Second {
		t.Fatalf("time left = %v, want about 2m", left)
	}

	expire(t, ctx, pool, `UPDATE admin_sessions SET last_seen_at = now() - interval '7 minutes'`)
	if _, err := store.ExtendSession(ctx, sess.ID); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("idle session err = %v, want ErrInvalidToken", err)
	}
}

func TestSessionEndsAtDoesNotCountAsActivity(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	token, _, err := login(store, ctx, u.Email, testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	_, sess, err := store.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := store.PutSessionPolicy(ctx, 360, 3600, nil); err != nil {
		t.Fatalf("policy: %v", err)
	}
	expire(t, ctx, pool, `UPDATE admin_sessions SET last_seen_at = now() - interval '2 minutes'`)
	ends, err := store.SessionEndsAt(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ends at: %v", err)
	}
	if left := time.Until(ends); left > 4*time.Minute+2*time.Second || left < 4*time.Minute-2*time.Second {
		t.Fatalf("time left = %v, want about 4m", left)
	}
	again, err := store.SessionEndsAt(ctx, sess.ID)
	if err != nil || !again.Equal(ends) {
		t.Fatalf("second read = %v, %v; want %v", again, err, ends)
	}
}
