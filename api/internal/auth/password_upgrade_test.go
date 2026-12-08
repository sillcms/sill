package auth

import (
	"errors"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"

	"gocms/api/internal/testdb"
)

func TestLoginUpgradeDoesNotOverwriteChangedHash(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	ctx := t.Context()
	u, err := store.CreateUser(ctx, "upgrade-race@example.test", "Upgrade Race", RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	legacy, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash legacy password: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, string(legacy)); err != nil {
		t.Fatalf("store legacy hash: %v", err)
	}

	salt := []byte("6543210fedcba987")
	replacementKey := argon2.IDKey([]byte("the replacement password"), salt, 2, 1024, 1, 32)
	replacement := formatArgon2idHash(salt, replacementKey, 2, 1024, 1)

	original := argon2IDKey
	entered := make(chan struct{})
	release := make(chan struct{})
	loginDone := make(chan error, 1)
	var closeEntered, closeRelease sync.Once
	unblock := func() { closeRelease.Do(func() { close(release) }) }
	argon2IDKey = func(password, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
		key := original(password, salt, timeCost, memory, threads, keyLen)
		closeEntered.Do(func() { close(entered) })
		<-release
		return key
	}
	defer func() {
		unblock()
		select {
		case err := <-loginDone:
			_ = err
		case <-time.After(2 * time.Second):
		}
		argon2IDKey = original
	}()

	go func() {
		_, _, _, err := store.Login(ctx, u.Email, "correct horse battery", LoginMetadata{})
		loginDone <- err
	}()
	select {
	case <-entered:
	case err := <-loginDone:
		t.Fatalf("login finished before its hash upgrade: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("login did not reach its hash upgrade")
	}

	if _, err := pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, replacement); err != nil {
		t.Fatalf("replace hash during login: %v", err)
	}
	unblock()
	if err := <-loginDone; !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("stale login err = %v, want ErrInvalidCredentials", err)
	}

	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored hash: %v", err)
	}
	if stored != replacement {
		t.Fatal("stale login overwrote the replacement password hash")
	}
	var sessions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_sessions WHERE user_id = $1`, u.ID).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 0 {
		t.Fatalf("stale login created %d sessions", sessions)
	}
}
