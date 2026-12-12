package backups

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

// seedRestoredTrash inserts a trashed entry backdated 45 days and a draft,
// and dumps the database the way a backup does.
func seedRestoredTrash(t *testing.T, pool *pgxpool.Pool) (trashed, draft uuid.UUID, dump string) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_restore", "psql"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	ctx := t.Context()
	trashed, draft = uuid.New(), uuid.New()
	for id, status := range map[uuid.UUID]string{trashed: "trash", draft: "draft"} {
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
			VALUES ($1, 'post', $2, 'en', $1, $3, 'Restored')`, id, "restored-"+status, status); err != nil {
			t.Fatalf("insert %s: %v", status, err)
		}
	}
	testdb.BackdateTrash(t, pool, trashed, 45)
	dump = filepath.Join(t.TempDir(), "site.dump")
	env := pgEnv(pool, pool.Config().ConnConfig.Database)
	if _, err := runTool(ctx, env, "pg_dump", "--no-password", "--format=custom", "--file="+dump); err != nil {
		t.Fatalf("pg_dump: %v", err)
	}
	return trashed, draft, dump
}

func assertFreshTrashClock(t *testing.T, pool *pgxpool.Pool, trashed, draft uuid.UUID) {
	t.Helper()
	var trashedAt, draftAt *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT trashed_at FROM entries WHERE id = $1), (SELECT trashed_at FROM entries WHERE id = $2)`,
		trashed, draft).Scan(&trashedAt, &draftAt); err != nil {
		t.Fatal(err)
	}
	if trashedAt == nil || time.Since(*trashedAt) > time.Minute {
		t.Errorf("restored trash trashed_at = %v, want about now", trashedAt)
	}
	if draftAt != nil {
		t.Errorf("draft trashed_at = %v, want NULL", draftAt)
	}
}

// pg_restore loads entries before it creates the trigger that sets
// trashed_at, so a restored entry keeps the backup's clock and the next purge
// would delete an entry restored to recover it. restoreDump restarts the
// clock in the restore's own transaction, so no crash or purge can come
// between the two.
func TestRestoreDumpGivesRestoredTrashFreshDays(t *testing.T) {
	pool := testdb.Open(t)
	trashed, draft, dump := seedRestoredTrash(t, pool)
	ctx := t.Context()
	toc, err := runTool(ctx, os.Environ(), "pg_restore", "--list", dump)
	if err != nil {
		t.Fatal(err)
	}
	listPath := dump + ".list"
	if err := os.WriteFile(listPath, []byte(restoreList(toc)), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := restoreDump(ctx, pgEnv(pool, pool.Config().ConnConfig.Database), pool.Config().ConnConfig.Database, listPath, dump); err != nil {
		t.Fatalf("restore: %v", err)
	}

	assertFreshTrashClock(t, pool, trashed, draft)
}

// The command-line restore must restart the clock too: the server's startup
// purge runs as soon as it comes up on the restored database.
func TestRestoreScriptGivesRestoredTrashFreshDays(t *testing.T) {
	pool := testdb.Open(t)
	trashed, draft, dump := seedRestoredTrash(t, pool)

	cmd := exec.CommandContext(t.Context(), "../../../scripts/restore.sh", "--force", dump)
	cmd.Env = append(os.Environ(), "RESTORE_DATABASE_URL="+pool.Config().ConnString(), "DATABASE_URL=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore.sh: %v\n%s", err, out)
	}

	assertFreshTrashClock(t, pool, trashed, draft)
}

// A backup from before entries had trashed_at must still restore: the reset
// does nothing when the column is missing.
func TestRestartTrashClockSQLSkipsADumpWithoutTrashedAt(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `ALTER TABLE entries DROP COLUMN trashed_at CASCADE`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, restartTrashClockSQL); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("reset without trashed_at: %v", err)
	}
}

var errRollback = errors.New("roll back")
