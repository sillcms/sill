package backups

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// startReplacing runs replaceDatabase in the background and returns once it waits
// for a lock, which other holds by then.
func startReplacing(t *testing.T, other func(ctx context.Context, tx pgx.Tx) error) (tx pgx.Tx, replaced <-chan error) {
	t.Helper()
	s, pool, _ := newTestStore(t)
	backup := backUp(t, s, pool)
	run := interruptedRestore(t, s, pool)
	path, list := fetchForRestore(t, s, backup)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Release)
	lock := takeLockOnly(t, pool)
	tx, err = conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if err := other(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- s.replaceDatabase(ctx, lock, run, path, list) }()
	for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
			AND application_name LIKE '`+restoreSession+`%' AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	return tx, done
}

// The other session has one table and asks for another that the restore gets
// before it.
func TestRestoreLetsASessionThatHasOneTableFinish(t *testing.T) {
	tx, replaced := startReplacing(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT 1 FROM webhook_endpoints`)
		return err
	})
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM entries, users`); err != nil {
		t.Errorf("a read that has one table and asks for others: %v", err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Error(err)
	}
	if err := <-replaced; err != nil {
		t.Errorf("the restore: %v", err)
	}
}

func TestNoLockWaitOfARestoreIsWithoutALimit(t *testing.T) {
	for _, tc := range []struct{ name, held, want string }{
		{"a table", `LOCK TABLE media IN ACCESS SHARE MODE`, "the tables to replace stayed in use"},
		// LOCK TABLE takes no sequences, so only pg_restore's script waits for one.
		{"what the script drops", `ALTER SEQUENCE deploys_id_seq CACHE 1`, "canceling statement due to lock timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usual := restoreLockWait
			t.Cleanup(func() { restoreLockWait = usual })
			restoreLockWait = time.Second
			_, replaced := startReplacing(t, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, tc.held)
				return err
			})
			if err := <-replaced; err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("a restore that waits for %s: %v; want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestACancelledLockStepSaysSo(t *testing.T) {
	tx, replaced := startReplacing(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `LOCK TABLE media IN ACCESS SHARE MODE`)
		return err
	})
	var cancelled bool
	if err := tx.QueryRow(t.Context(), `SELECT coalesce(bool_or(pg_cancel_backend(pid)), false) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE '%sill.lock_wait%'`).Scan(&cancelled); err != nil || !cancelled {
		t.Fatalf("no lock step to cancel: %v", err)
	}
	if err := <-replaced; err == nil || !strings.Contains(err.Error(), "canceling statement due to user request") {
		t.Errorf("a cancelled lock step: %v", err)
	}
}

// The other session gives up one table after another, each before the restore's
// wait for it runs out, so a single try goes on past the limit and gets them all.
func TestRestoreGivesUpATryThatGoesOnPastTheLimit(t *testing.T) {
	usual := restoreLockWait
	t.Cleanup(func() { restoreLockWait = usual })
	restoreLockWait = time.Second
	// In the order in which the restore locks them.
	tables := []string{"entries", "media", "menus", "redirects", "releases", "terms", "users", "webhook_endpoints"}
	tx, replaced := startReplacing(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, table := range slices.Backward(tables) {
			if _, err := tx.Exec(ctx, `SAVEPOINT before_`+table+`; LOCK TABLE `+table+` IN ACCESS SHARE MODE`); err != nil {
				return err
			}
		}
		return nil
	})
	for _, table := range tables {
		time.Sleep(250 * time.Millisecond)
		if _, err := tx.Exec(t.Context(), `ROLLBACK TO before_`+table); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-replaced; err == nil || !strings.Contains(err.Error(), "the tables to replace stayed in use") {
		t.Errorf("a restore that got its tables after 2 seconds, with a limit of 1: %v", err)
	}
}

func TestCopyScriptChangesOnlyTheHeader(t *testing.T) {
	const off = "SET lock_timeout = 0;\n"
	rows := strings.Repeat("row\n", 100) + off
	for _, tc := range []struct{ name, script, want string }{
		{"header", "BEGIN;\n" + off + rows, "BEGIN;\nSET lock_timeout = '5ms';\n" + rows},
		{"no such line in the header", "BEGIN;\n" + rows, "BEGIN;\n" + rows},
		{"no line break at the end", "BEGIN;\nCOMMIT;", "BEGIN;\nCOMMIT;"},
	} {
		var got strings.Builder
		if err := copyScript(&got, strings.NewReader(tc.script), "5ms"); err != nil || got.String() != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, got.String(), err, tc.want)
		}
	}
}
