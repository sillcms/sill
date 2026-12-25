package auth_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestLoginRecordsMetadataAndHistory(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	meta := auth.LoginMetadata{IPAddress: "203.0.113.10", UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X) Version/17.0 Safari/605.1.15"}

	if _, err := store.Login(ctx, u.Email, "wrong password!!", meta); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong password err = %v, want ErrInvalidCredentials", err)
	}
	loginResult, err := store.Login(ctx, u.Email, testPassword, meta)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	token, expiresAt := loginResult.SessionToken, loginResult.ExpiresAt
	if until := time.Until(expiresAt); until < 23*time.Hour || until > 24*time.Hour+time.Minute {
		t.Fatalf("default session lifetime = %s, want about 24h", until)
	}
	_, sess, err := store.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve session: %v", err)
	}
	if sess.IPAddress != meta.IPAddress || sess.UserAgent != meta.UserAgent {
		t.Fatalf("session metadata = %q %q, want %q %q", sess.IPAddress, sess.UserAgent, meta.IPAddress, meta.UserAgent)
	}

	sessions, err := store.ListSessions(ctx, u.ID, sess.ID, 50, 0)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(sessions) != 1 || !sessions[0].Current || sessions[0].Device != "Safari on macOS" {
		t.Fatalf("sessions = %+v, want the current Safari on macOS session", sessions)
	}

	history, err := store.ListLoginHistory(ctx, u.ID, auth.LoginHistoryFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("list login history: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history len = %d, want failure and success", len(history))
	}
	seen := map[bool]auth.LoginHistoryEntry{}
	for _, entry := range history {
		seen[entry.Success] = entry
		if entry.Email != u.Email || entry.IPAddress != meta.IPAddress || entry.UserAgent != meta.UserAgent {
			t.Errorf("history entry metadata = %+v", entry)
		}
	}
	if !seen[true].Success || seen[false].Success {
		t.Fatalf("history success flags = %+v", history)
	}
}

func TestListAndRevokeSessions(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u := userWithPassword(t, ctx, store)
	firstResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{IPAddress: "198.51.100.1", UserAgent: "Firefox/131.0 Linux"})
	if err != nil {
		t.Fatalf("first login: %v", err)
	}
	secondResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{IPAddress: "198.51.100.2", UserAgent: "Chrome/131.0 Windows"})
	if err != nil {
		t.Fatalf("second login: %v", err)
	}
	_, firstSession, err := store.ResolveSession(ctx, firstResult.SessionToken)
	if err != nil {
		t.Fatalf("resolve first: %v", err)
	}
	_, secondSession, err := store.ResolveSession(ctx, secondResult.SessionToken)
	if err != nil {
		t.Fatalf("resolve second: %v", err)
	}

	other, err := store.CreateUser(ctx, "other@example.test", "Other", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create other user: %v", err)
	}
	otherToken := strings.Repeat("a", 64)
	otherHash := auth.HashToken(otherToken)
	otherSessionID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 day')`, otherSessionID, other.ID, otherHash[:]); err != nil {
		t.Fatalf("insert other session: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, otherToken); err != nil {
		t.Fatalf("resolve other user's session before revocation attempt: %v", err)
	}

	sessions, err := store.ListSessions(ctx, u.ID, secondSession.ID, 50, 0)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions len = %d, want only the user's two sessions", len(sessions))
	}
	if !sessions[0].Current || sessions[0].ID != secondSession.ID {
		t.Fatalf("first listed session = %+v, want the current second session", sessions[0])
	}
	if err := store.RevokeSession(ctx, u.ID, uuid.New()); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("revoke unknown err = %v, want ErrNotFound", err)
	}
	if err := store.RevokeSession(ctx, u.ID, otherSessionID); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("revoke another user's session err = %v, want ErrNotFound", err)
	}
	if _, _, err := store.ResolveSession(ctx, otherToken); err != nil {
		t.Fatalf("other user's session after revocation attempt: %v", err)
	}
	if err := store.RevokeSession(ctx, u.ID, firstSession.ID); err != nil {
		t.Fatalf("revoke first: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, firstResult.SessionToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("revoked session err = %v, want ErrInvalidToken", err)
	}
	if _, _, err := store.ResolveSession(ctx, secondResult.SessionToken); err != nil {
		t.Fatalf("second session after revoking first: %v", err)
	}

	if err := store.RevokeOtherSessions(ctx, u.ID, secondSession.ID); err != nil {
		t.Fatalf("revoke other sessions: %v", err)
	}
	var otherCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, other.ID).Scan(&otherCount); err != nil || otherCount != 1 {
		t.Fatalf("other user's sessions = %d, %v; want 1", otherCount, err)
	}
}

func TestSessionPolicyValidationAndEnforcement(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	policy, err := store.GetSessionPolicy(ctx)
	if err != nil {
		t.Fatalf("get policy: %v", err)
	}
	if policy.IdleTimeoutSeconds != auth.DefaultSessionIdleSeconds || policy.AbsoluteLifetimeSeconds != auth.DefaultSessionAbsoluteSeconds {
		t.Fatalf("default policy = %+v", policy)
	}

	tests := []struct {
		name      string
		idle      int
		absolute  int
		wantField string
	}{
		{name: "idle too short", idle: 59, absolute: 300, wantField: "idle_timeout_seconds"},
		{name: "absolute too short", idle: 60, absolute: 299, wantField: "absolute_lifetime_seconds"},
		{name: "idle over absolute", idle: 301, absolute: 300, wantField: "idle_timeout_seconds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.PutSessionPolicy(ctx, tt.idle, tt.absolute, nil)
			var verr auth.ValidationError
			if !errors.As(err, &verr) || verr.Field != tt.wantField {
				t.Fatalf("PutSessionPolicy(%d, %d) err = %v, want field %q", tt.idle, tt.absolute, err, tt.wantField)
			}
		})
	}

	policy, err = store.PutSessionPolicy(ctx, 60, 300, nil)
	if err != nil {
		t.Fatalf("put policy: %v", err)
	}
	if policy.IdleTimeoutSeconds != 60 || policy.AbsoluteLifetimeSeconds != 300 {
		t.Fatalf("stored policy = %+v", policy)
	}
	u := userWithPassword(t, ctx, store)
	loginResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	token, expiresAt := loginResult.SessionToken, loginResult.ExpiresAt
	if until := time.Until(expiresAt); until < 240*time.Second || until > 301*time.Second {
		t.Fatalf("absolute lifetime = %s, want about 300s", until)
	}
	if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET last_seen_at = now() - interval '61 seconds'`); err != nil {
		t.Fatalf("idle out session: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, token); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("idle session err = %v, want ErrInvalidToken", err)
	}

	loginResult, err = store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{})
	token = loginResult.SessionToken
	if err != nil {
		t.Fatalf("second login: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET created_at = now() - interval '301 seconds', last_seen_at = now()`); err != nil {
		t.Fatalf("age session: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, token); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("absolutely expired session err = %v, want ErrInvalidToken", err)
	}
}

func TestSessionRotationAndGraceToken(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	if err := store.EnableSessionRotation("test-only session secret"); err != nil {
		t.Fatalf("enable rotation: %v", err)
	}
	u := userWithPassword(t, ctx, store)
	loginResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{})
	oldToken := loginResult.SessionToken
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET token_created_at = now() - interval '16 minutes'`); err != nil {
		t.Fatalf("age token: %v", err)
	}

	_, sess, err := store.ResolveSession(ctx, oldToken)
	if err != nil {
		t.Fatalf("resolve due token: %v", err)
	}
	newToken := sess.RefreshedToken
	if newToken == "" || newToken == oldToken {
		t.Fatalf("rotated token %q, want a fresh token", newToken)
	}
	if _, _, err := store.ResolveSession(ctx, newToken); err != nil {
		t.Fatalf("new token does not resolve: %v", err)
	}
	_, grace, err := store.ResolveSession(ctx, oldToken)
	if err != nil {
		t.Fatalf("old token in grace does not resolve: %v", err)
	}
	if grace.RefreshedToken != newToken {
		t.Fatalf("grace successor %q, want the rotated token", grace.RefreshedToken)
	}
	var sealed string
	if err := pool.QueryRow(ctx, `SELECT successor FROM session_token_grace`).Scan(&sealed); err != nil {
		t.Fatalf("read grace successor: %v", err)
	}
	if sealed == newToken || strings.Contains(sealed, newToken) {
		t.Fatal("grace row stores the successor token in plaintext")
	}
	if _, err := pool.Exec(ctx, `UPDATE session_token_grace SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatalf("expire grace: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, oldToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expired grace token err = %v, want ErrInvalidToken", err)
	}
}

func TestPassiveResolveRotatesWithoutTouchingLastSeen(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	if err := store.EnableSessionRotation("test-only session secret"); err != nil {
		t.Fatalf("enable rotation: %v", err)
	}
	u := userWithPassword(t, ctx, store)
	loginResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET token_created_at = now() - interval '16 minutes',
		last_seen_at = now() - interval '30 minutes'`); err != nil {
		t.Fatalf("age session: %v", err)
	}
	var before time.Time
	if err := pool.QueryRow(ctx, `SELECT last_seen_at FROM admin_sessions`).Scan(&before); err != nil {
		t.Fatalf("read last_seen_at: %v", err)
	}

	_, sess, err := store.ResolveSessionPassive(ctx, loginResult.SessionToken)
	if err != nil {
		t.Fatalf("passive resolve: %v", err)
	}
	if sess.RefreshedToken == "" || sess.RefreshedToken == loginResult.SessionToken {
		t.Fatalf("passive resolve did not rotate the due token: %q", sess.RefreshedToken)
	}
	var after time.Time
	if err := pool.QueryRow(ctx, `SELECT last_seen_at FROM admin_sessions`).Scan(&after); err != nil {
		t.Fatalf("read last_seen_at: %v", err)
	}
	if !after.Equal(before) {
		t.Fatalf("last_seen_at moved from %v to %v on a passive resolve", before, after)
	}
}

func TestSessionGraceDecryptionFailureIsRejected(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	if err := store.EnableSessionRotation("test-only session secret"); err != nil {
		t.Fatalf("enable rotation: %v", err)
	}
	u := userWithPassword(t, ctx, store)
	loginResult, err := store.Login(ctx, u.Email, testPassword, auth.LoginMetadata{})
	oldToken := loginResult.SessionToken
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET token_created_at = now() - interval '16 minutes'`); err != nil {
		t.Fatalf("age token: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, oldToken); err != nil {
		t.Fatalf("resolve due token: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE session_token_grace SET successor = 'not a sealed token'`); err != nil {
		t.Fatalf("corrupt grace successor: %v", err)
	}
	if _, _, err := store.ResolveSession(ctx, oldToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("undecryptable grace token err = %v, want ErrInvalidToken", err)
	}
}

func TestSessionSealer(t *testing.T) {
	sealer, err := auth.NewSealer(auth.RotationKey("test-only session secret"))
	if err != nil {
		t.Fatalf("new sealer: %v", err)
	}
	oldHash := auth.HashToken(strings.Repeat("a", 64))
	sealed, err := sealer.Seal("successor", oldHash)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if got, err := sealer.Open(sealed, oldHash); err != nil || got != "successor" {
		t.Fatalf("open = %q, %v; want successor", got, err)
	}
	if _, err := sealer.Open(sealed, auth.HashToken(strings.Repeat("b", 64))); err == nil {
		t.Fatal("sealed token opened for another old token hash")
	}
}
