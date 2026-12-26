package auth_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// open runs sql in a transaction that stays open until the test ends.
func open(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	tx, err := pool.BeginTx(context.Background(), pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func tokens(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM api_tokens WHERE user_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func userWithToken(t *testing.T, pool *pgxpool.Pool, role string) (*auth.Store, uuid.UUID) {
	t.Helper()
	store, id := auth.NewStore(pool), testdb.User(t, pool, role)
	if _, _, err := store.CreateToken(t.Context(), id, "own", nil); err != nil {
		t.Fatal(err)
	}
	return store, id
}

// A save in progress names its author, and must not hold up closing the account.
func TestDeactivationDoesNotWaitForARowThatNamesTheUser(t *testing.T) {
	for _, role := range []string{"author", "administrator"} {
		t.Run(role, func(t *testing.T) {
			pool := testdb.Open(t)
			testdb.User(t, pool, "administrator")
			store, id := userWithToken(t, pool, role)
			entry := uuid.New()
			open(t, pool, `INSERT INTO entries (id, type, slug, lang, translation_group, title, author_id)
				VALUES ($1, 'post', $2, 'en', $1, 'Open save', $3)`, entry, "open-"+entry.String(), id)

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if _, err := store.DeactivateUser(ctx, id); err != nil {
				t.Fatalf("deactivate during the user's save: %v", err)
			}
		})
	}
}

// A request that holds the user's row delays the deactivation, not the end of
// their access.
func TestDeactivationEndsAccessBeforeItWaits(t *testing.T) {
	pool := testdb.Open(t)
	store, id := userWithToken(t, pool, "author")
	open(t, pool, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, id)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := store.DeactivateUser(ctx, id); err == nil {
		t.Fatal("deactivation did not wait for the share lock")
	}
	if n := tokens(t, pool, id); n != 0 {
		t.Fatalf("tokens while the deactivation waits = %d, want 0", n)
	}
}

// A save that names the user holds up deleting them, not the end of their access.
func TestDeletionEndsAccessBeforeItWaits(t *testing.T) {
	auth.LeaveLockTimeout(t, time.Second)
	pool := testdb.Open(t)
	store, id := userWithToken(t, pool, "author")
	open(t, pool, `SELECT 1 FROM users WHERE id = $1 FOR KEY SHARE`, id)

	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	_, err := store.DeleteUser(ctx, id)
	if err == nil {
		t.Fatal("the deletion did not wait for the row that names the user")
	}
	if !strings.Contains(err.Error(), "sessions and tokens have already ended") || !strings.Contains(err.Error(), "try again in a few seconds") {
		t.Fatalf("deletion error = %q, want it to say access ended and when to try again", err)
	}
	if n := tokens(t, pool, id); n != 0 {
		t.Fatalf("tokens while the deletion waits = %d, want 0", n)
	}
}

// An administrator's access stays until the last-administrator check can run,
// so a busy answer must not say it ended.
func TestBusyDeletionOfAnAdministratorDoesNotClaimAccessEnded(t *testing.T) {
	auth.LeaveLockTimeout(t, time.Second)
	pool := testdb.Open(t)
	testdb.User(t, pool, "administrator")
	store, id := userWithToken(t, pool, "administrator")
	open(t, pool, `SELECT 1 FROM users WHERE id = $1 FOR KEY SHARE`, id)

	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	_, err := store.DeleteUser(ctx, id)
	if err == nil {
		t.Fatal("the deletion did not wait for the row that names the administrator")
	}
	if strings.Contains(err.Error(), "sessions and tokens have already ended") {
		t.Fatalf("deletion error = %q, want no claim that the administrator's access ended", err)
	}
	if n := tokens(t, pool, id); n != 1 {
		t.Fatalf("tokens while the administrator's deletion waits = %d, want 1", n)
	}
}

func TestRefusedDeactivationKeepsTheLastAdministratorsAccess(t *testing.T) {
	pool := testdb.Open(t)
	testdb.Reset(t, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'editor' WHERE role = 'administrator'`); err != nil {
		t.Fatal(err)
	}
	store, id := userWithToken(t, pool, "administrator")
	_, err := store.DeactivateUser(t.Context(), id)
	if _, ok := errors.AsType[auth.ValidationError](err); !ok {
		t.Fatalf("deactivate the last administrator = %v, want a refusal", err)
	}
	if n := tokens(t, pool, id); n != 1 {
		t.Fatalf("tokens after the refusal = %d, want 1", n)
	}
}

// Two administrators deactivated at the same time: the one who is refused keeps
// their access.
func TestConcurrentDeactivationsLeaveAnAdministratorWithAccess(t *testing.T) {
	pool := testdb.Open(t)
	testdb.Reset(t, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'editor' WHERE role = 'administrator'`); err != nil {
		t.Fatal(err)
	}
	store, first := userWithToken(t, pool, "administrator")
	_, second := userWithToken(t, pool, "administrator")
	ids := []uuid.UUID{first, second}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	deactivate := func(id uuid.UUID) func() error {
		return func() error { _, err := store.DeactivateUser(t.Context(), id); return err }
	}
	errs := testdb.Queue(t, pool, lockUser, ids[0], deactivate(ids[0]), deactivate(ids[1]))
	refused := 0
	for i, id := range ids {
		err, want := errs[i], 0
		if _, ok := errors.AsType[auth.ValidationError](err); ok {
			refused++
			want = 1
		} else if err != nil {
			t.Fatal(err)
		}
		if n := tokens(t, pool, id); n != want {
			t.Errorf("deactivate = %v with %d tokens left, want %d", err, n, want)
		}
	}
	if refused != 1 {
		t.Errorf("refused deactivations = %d, want 1", refused)
	}
}

// A promotion that waits for the user's own requests comes first: the user is an
// administrator by the time the deactivation is refused, and keeps their access.
func TestDeactivationWaitsForAPromotion(t *testing.T) {
	pool := testdb.Open(t)
	testdb.Reset(t, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'editor' WHERE role = 'administrator'`); err != nil {
		t.Fatal(err)
	}
	store, id := userWithToken(t, pool, "author")
	errs := testdb.Queue(t, pool, lockUser, id,
		func() error { _, err := store.UpdateUserRole(t.Context(), id, auth.RoleAdministrator); return err },
		func() error { _, err := store.DeactivateUser(t.Context(), id); return err })
	if errs[0] != nil {
		t.Fatalf("promote: %v", errs[0])
	}
	if _, ok := errors.AsType[auth.ValidationError](errs[1]); !ok {
		t.Errorf("deactivate the only administrator = %v, want a refusal", errs[1])
	}
	if n := tokens(t, pool, id); n != 1 {
		t.Errorf("tokens of the administrator after the refusal = %d, want 1", n)
	}
}

func TestDeactivationGivesUpOnALockedAdministrator(t *testing.T) {
	auth.LeaveLockTimeout(t, time.Second)
	pool := testdb.Open(t)
	testdb.User(t, pool, "administrator")
	store, id := userWithToken(t, pool, "administrator")
	open(t, pool, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, id)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := store.DeactivateUser(ctx, id); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("deactivate a locked administrator = %v, want a conflict", err)
	} else if !strings.Contains(err.Error(), "try again in a few seconds") {
		t.Fatalf("deactivate a locked administrator = %q, want it to say when to try again", err)
	}
	if n := tokens(t, pool, id); n != 1 {
		t.Fatalf("tokens after giving up = %d, want 1", n)
	}
}

func TestDeactivationGivesUpOnALockedToken(t *testing.T) {
	auth.LeaveLockTimeout(t, time.Second)
	pool := testdb.Open(t)
	store, id := userWithToken(t, pool, "author")
	open(t, pool, `SELECT 1 FROM api_tokens WHERE user_id = $1 FOR UPDATE`, id)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := store.DeactivateUser(ctx, id); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("deactivate a user whose token is locked = %v, want a conflict", err)
	}
	var active bool
	if err := pool.QueryRow(t.Context(), `SELECT deactivated_at IS NULL FROM users WHERE id = $1`, id).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if n := tokens(t, pool, id); !active || n != 1 {
		t.Fatalf("after giving up: active = %v with %d tokens, want an active user with 1", active, n)
	}
}

// Everything that ends access takes the sessions before the tokens, so that no two
// of them can wait for each other.
func TestDeactivationEndsSessionsBeforeTokens(t *testing.T) {
	pool := testdb.Open(t)
	store, id := userWithToken(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, token_hash, user_id, expires_at)
		VALUES (gen_random_uuid(), decode(md5('a') || md5('b'), 'hex'), $1, now() + interval '1 hour')`, id); err != nil {
		t.Fatal(err)
	}
	open(t, pool, `SELECT 1 FROM admin_sessions WHERE user_id = $1 FOR UPDATE`, id)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = store.DeactivateUser(ctx, id) }()
	defer func() { cancel(); <-done }()
	for waiting, end := false, time.Now().Add(5*time.Second); !waiting; {
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'DELETE FROM admin_sessions%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(end) {
			t.Fatal("the deactivation never waited for the session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := pool.Exec(t.Context(), `SELECT 1 FROM api_tokens WHERE user_id = $1 FOR UPDATE NOWAIT`, id); err != nil {
		t.Errorf("a token is locked while the deactivation waits for a session: %v", err)
	}
}
