package backups

import (
	"context"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

// heldLock is the FROM clause that finds the session holding the operations lock.
var heldLock = `FROM pg_locks WHERE locktype = 'advisory' AND granted
	AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
	AND objsubid = 1 AND (classid::bigint << 32) | objid::bigint = ` + strconv.FormatInt(opsLockKey, 10)

// endLockSession is the SQL that closes that session, as an idle limit or an
// operator does.
var endLockSession = `pg_terminate_backend(pid) ` + heldLock

// endLockSessionWhen ends the lock's session in the transaction that makes when
// true on a row of table, and holds that transaction open for a second.
func endLockSessionWhen(t *testing.T, pool *pgxpool.Pool, table, when string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_end_lock_session() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM `+endLockSession+`;
			PERFORM pg_sleep(1);
			RETURN NULL;
		END $$;
		CREATE OR REPLACE TRIGGER test_end_lock_session AFTER UPDATE ON `+table+`
			FOR EACH ROW WHEN (`+when+`) EXECUTE FUNCTION test_end_lock_session()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_end_lock_session() CASCADE`); err != nil {
			t.Error(err)
		}
	})
}

func reportQuietLocksAtOnce(t *testing.T) {
	t.Helper()
	before := lockQuiet
	lockQuiet = 0
	t.Cleanup(func() { lockQuiet = before })
}

func TestRestoreThatLosesItsLockBringsNoSessionBack(t *testing.T) {
	for _, tc := range []struct {
		name, table, when string
		replaced          bool // the database is the backup's when the lock is lost
	}{
		{"during the pre-restore backup", "backups", "NEW.kind = 'pre_restore' AND NEW.progress = 30", false},
		{"after pg_restore", "restore_drills", "NEW.progress = 95 AND OLD.progress <> 95", true},
	} {
		for _, recoveredBy := range []string{"the same server", "another server"} {
			t.Run(tc.name+", recovered by "+recoveredBy, func(t *testing.T) {
				s, pool, _ := newTestStore(t)
				token := addSession(t, pool)
				users := auth.NewStore(pool)
				if _, _, err := users.ResolveSession(t.Context(), token); err != nil {
					t.Fatalf("session before the backup: %v", err)
				}
				backupID := backUp(t, s, pool)
				afterBackup := testdb.User(t, pool, "editor")
				endLockSessionWhen(t, pool, tc.table, tc.when)
				recoverer := s
				if recoveredBy == "another server" {
					recoverer = NewStore(pool, s.jobs, s.driver, s.cfg)
				}
				keepRecovering(t, recoverer)

				runID, err := runRestore(t, s, pool, backupID)
				if err == nil {
					t.Error("the restore job succeeded without its lock")
				}
				waitForOpenSite(t, s, pool)
				if n := countSessions(t, pool); n != 0 {
					t.Errorf("sessions after the restore = %d, want 0", n)
				}
				if _, _, err := users.ResolveSession(t.Context(), token); err == nil {
					t.Error("a session from the backup is accepted")
				}
				run, err := s.GetRun(t.Context(), runID)
				if err != nil {
					t.Fatal(err)
				}
				if run.Status != "failed" || !strings.Contains(run.Error, "lost its lock") {
					t.Errorf("run = %s, %q; want failed, naming the lost lock", run.Status, run.Error)
				}
				var kept bool
				if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, afterBackup).Scan(&kept); err != nil {
					t.Fatal(err)
				}
				if kept == tc.replaced {
					t.Errorf("the user added after the backup is there = %v, want %v", kept, !tc.replaced)
				}
			})
		}
	}
}

func TestRestoreStopsPgRestoreWhenItLosesItsLock(t *testing.T) {
	s, pool, _ := newTestStore(t)
	token := addSession(t, pool)
	backupID := backUp(t, s, pool)
	afterBackup := testdb.User(t, pool, "editor")
	done := make(chan error, 1)
	go func() {
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id) VALUES ($1, 'restore', $2)`, id, backupID); err != nil {
			done <- err
			return
		}
		done <- NewRunWorker(s).Work(t.Context(), &river.Job[RunArgs]{
			JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
			Args:   RunArgs{RunID: id, Force: true},
		})
	}()
	waitFor := func(what, query string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var ok bool
			if err := pool.QueryRow(t.Context(), query).Scan(&ok); err != nil {
				t.Fatal(err)
			}
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("waited too long for %s", what)
			}
		}
	}
	waitFor("the pre-restore backup", `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE pre_restore_backup IS NOT NULL)`)
	// pg_restore cannot drop the table while this transaction reads it. The
	// fence waits for older transactions, so it starts after the fence.
	reader, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Rollback(context.Background()) })
	if _, err := reader.Exec(t.Context(), `LOCK TABLE admin_sessions IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	waitFor("pg_restore", `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
		WHERE datname = current_database() AND application_name LIKE '`+restoreSession+`%' AND wait_event_type = 'Lock')`)
	if _, err := pool.Exec(t.Context(), `SELECT `+endLockSession); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("the restore job succeeded without its lock")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pg_restore still running 5s after the restore lost its lock")
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || !fenced {
		t.Errorf("fenced = %v, err %v; a restore without its lock lifted the fence", fenced, err)
	}
	if err := reader.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	keepRecovering(t, NewStore(pool, s.jobs, s.driver, s.cfg))
	waitForOpenSite(t, s, pool)
	if _, _, err := auth.NewStore(pool).ResolveSession(t.Context(), token); err == nil {
		t.Error("a session from the backup is accepted")
	}
	waitFor("the user added after the backup", `SELECT EXISTS (SELECT 1 FROM users WHERE id = '`+afterBackup.String()+`')`)
}

// A pg_restore can outlive its server and commit after recovery finished.
func TestSessionOlderThanARestoreIsRefusedForGood(t *testing.T) {
	s, pool, _ := newTestStore(t)
	token := addSession(t, pool)
	users := auth.NewStore(pool)
	var session []byte
	if err := pool.QueryRow(t.Context(), `SELECT to_jsonb(s) FROM admin_sessions s`).Scan(&session); err != nil {
		t.Fatal(err)
	}
	id, preID := uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status) VALUES ($1, 'pre_restore', 'succeeded')`, preID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, started_at, pre_restore_backup)
		VALUES ($1, 'restore', 'running', now(), $2)`, id, preID); err != nil {
		t.Fatal(err)
	}
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Fatalf("fenced = %v, err %v after recovery", fenced, err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions SELECT * FROM jsonb_populate_record(NULL::admin_sessions, $1)`, session); err != nil {
		t.Fatal(err)
	}
	if _, _, err := users.ResolveSession(t.Context(), token); err == nil {
		t.Error("a session from before the restore is accepted once the fence is down")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET created_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := users.ResolveSession(t.Context(), token); err != nil {
		t.Errorf("a sign-in after the restore is refused: %v", err)
	}
}

// waitForRestoreSessions lets the backend of an earlier restore finish
// dropping its temporary tables before a backup lists the database.
func waitForRestoreSessions(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var open bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND application_name LIKE '`+restoreSession+`%')`).Scan(&open); err != nil {
			t.Fatal(err)
		}
		if !open {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a restore session is still open")
		}
	}
}

func TestWaitForRestoreSessionsWaits(t *testing.T) {
	pool := testdb.Open(t)
	cfg := pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = restoreSession + uuid.NewString()
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(t.Context(), `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		time.Sleep(100 * time.Millisecond)
		_ = conn.Close(context.Background())
	}()
	t.Cleanup(func() { <-closed })
	start := time.Now()
	waitForRestoreSessions(t, pool)
	if elapsed := time.Since(start); elapsed < 90*time.Millisecond {
		t.Errorf("the wait took %s, want it to last until the restore session ends", elapsed)
	}
}

// interruptedRestore records a run that left the site fenced.
func interruptedRestore(t *testing.T, s *Store, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, 'restore', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE restore_drills SET status = 'failed' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The interrupted restore's pg_restore can still run on another server.
func TestRecoveryStopsARestoreStillRunning(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := interruptedRestore(t, s, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE restore_drills SET status = 'running' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = restoreSession + uuid.NewString()
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// holdRun keeps the run's row locked until the restore ends.
	if _, err := tx.Exec(t.Context(), `SELECT FROM restore_drills WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Fatalf("fenced = %v, err %v after recovery", fenced, err)
	}
	if err := tx.Commit(t.Context()); err == nil {
		t.Error("the old restore committed after the site opened again")
	}
}

func takeLock(t *testing.T, s *Store) opsLock {
	t.Helper()
	lock, err := s.lockOps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lock.release)
	return lock
}

// fetchForRestore returns the two files replaceDatabase reads.
func fetchForRestore(t *testing.T, s *Store, backup uuid.UUID) (path, list string) {
	t.Helper()
	_, path, err := s.fetch(t.Context(), backup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	toc, err := runTool(t.Context(), os.Environ(), "pg_restore", "--list", path)
	if err != nil {
		t.Fatal(err)
	}
	if list, err = writeRestoreList(toc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(list) })
	return path, list
}

// The interrupted restore's server can start pg_restore just after recovery.
func TestRestoreThatConnectsAfterRecoveryChangesNothing(t *testing.T) {
	s, pool, _ := newTestStore(t)
	backup := backUp(t, s, pool)
	late := interruptedRestore(t, s, pool)
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	written := testdb.User(t, pool, "editor")
	userExists := func() (ok bool) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, written).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	path, list := fetchForRestore(t, s, backup)
	lock := takeLock(t, s)
	refused := func(when string) {
		t.Helper()
		if err := s.replaceDatabase(t.Context(), lock, late, path, list); err == nil {
			t.Errorf("%s: the old restore replaced the database", when)
		}
		if !userExists() {
			t.Errorf("%s: a user added after recovery is gone", when)
		}
	}
	refused("after recovery")
	next := interruptedRestore(t, s, pool)
	refused("while another restore holds writes off")
	if err := s.replaceDatabase(t.Context(), lock, next, path, list); err != nil {
		t.Fatalf("the restore that holds writes off: %v", err)
	}
	if userExists() {
		t.Error("the restore that holds writes off did not replace the database")
	}
}

// pg_restore writes a COMMIT of its own around large objects. The restore here
// fails after them, while it builds an index.
func TestRestoreWithLargeObjectsIsOneTransaction(t *testing.T) {
	s, pool, _ := newTestStore(t)
	waitForRestoreSessions(t, pool)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TABLE IF EXISTS test_late_index, test_stop_index;
			DROP FUNCTION IF EXISTS test_index_value(int);
			SELECT lo_unlink(oid) FROM pg_largeobject_metadata`); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(t.Context(), `
		SELECT lo_from_bytea(0, 'large object');
		CREATE FUNCTION test_index_value(v int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$
		BEGIN
			IF to_regclass('public.test_stop_index') IS NOT NULL THEN
				RAISE EXCEPTION 'index stopped';
			END IF;
			RETURN v;
		END $$;
		CREATE TABLE test_late_index (v int);
		INSERT INTO test_late_index VALUES (1);
		CREATE INDEX ON test_late_index (test_index_value(v))`); err != nil {
		t.Fatal(err)
	}
	backup := backUp(t, s, pool)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE test_stop_index ()`); err != nil {
		t.Fatal(err)
	}
	written := testdb.User(t, pool, "editor")
	lock := takeLock(t, s)
	id := interruptedRestore(t, s, pool)
	path, list := fetchForRestore(t, s, backup)
	if err := s.replaceDatabase(t.Context(), lock, id, path, list); err == nil || !strings.Contains(err.Error(), "index stopped") {
		t.Fatalf("restore error = %v, want the stopped index", err)
	}
	var kept bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, written).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if !kept {
		t.Error("the failed restore replaced the users table")
	}
	if _, err := pool.Exec(t.Context(), `DROP TABLE test_stop_index`); err != nil {
		t.Fatal(err)
	}
	if err := s.replaceDatabase(t.Context(), lock, id, path, list); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var data string
	if err := pool.QueryRow(t.Context(), `SELECT convert_from(lo_get(oid), 'UTF8') FROM pg_largeobject_metadata`).Scan(&data); err != nil || data != "large object" {
		t.Errorf("large object = %q, err %v", data, err)
	}
}

// When a server dies, its psql can still have the COMMIT to run. Here the lock's
// session ends while psql builds an index, and nothing stops replaceDatabase.
func TestRestoreCannotCommitWithoutItsLock(t *testing.T) {
	s, pool, _ := newTestStore(t)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TABLE IF EXISTS test_late_index, test_hold_index;
			DROP FUNCTION IF EXISTS test_index_value(int)`); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(t.Context(), `
		CREATE FUNCTION test_index_value(v int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$
		BEGIN
			WHILE to_regclass('public.test_hold_index') IS NOT NULL AND EXISTS (SELECT `+heldLock+`) LOOP
				PERFORM pg_sleep(0.05);
			END LOOP;
			RETURN v;
		END $$;
		CREATE TABLE test_late_index (v int);
		INSERT INTO test_late_index VALUES (1);
		CREATE INDEX ON test_late_index (test_index_value(v))`); err != nil {
		t.Fatal(err)
	}
	backup := backUp(t, s, pool)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE test_hold_index ()`); err != nil {
		t.Fatal(err)
	}
	written := testdb.User(t, pool, "editor")
	lock := takeLock(t, s)
	id := interruptedRestore(t, s, pool)
	path, list := fetchForRestore(t, s, backup)
	done := make(chan error, 1)
	go func() { done <- s.replaceDatabase(t.Context(), lock, id, path, list) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var building bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND application_name LIKE '`+restoreSession+`%' AND wait_event = 'PgSleep')`).Scan(&building); err != nil {
			t.Fatal(err)
		}
		if building {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("psql never reached the index")
		}
	}
	if _, err := pool.Exec(t.Context(), `SELECT `+endLockSession); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "lost its lock") {
		t.Errorf("restore error = %v, want the lost lock", err)
	}
	var kept bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, written).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if !kept {
		t.Error("the restore replaced the database after its lock was gone")
	}
}

// The recovering server loses the lock while it marks an abandoned run failed.
func TestRecoveryThatLosesItsLockMarksNothing(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status) VALUES ($1, 'manual', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	endLockSessionWhen(t, pool, "backups", "NEW.status = 'failed'")
	if err := s.Recover(t.Context()); err == nil {
		t.Error("recovery went on without its lock")
	}
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM backups WHERE id = $1`, id).Scan(&status); err != nil || status != "running" {
		t.Errorf("run = %q, err %v, want it still running", status, err)
	}
}

// A crash after the fence came down leaves only the run's own status.
func TestRunLeftRunningIsMarkedFailedLater(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, started_at) VALUES ($1, 'restore', 'running', now())`, id); err != nil {
		t.Fatal(err)
	}
	keepRecovering(t, s)
	var status string
	for deadline := time.Now().Add(5 * time.Second); status != "failed"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("status = %q, want failed", status)
		}
		if err := pool.QueryRow(t.Context(), `SELECT status FROM restore_drills WHERE id = $1`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupFinishesAnInterruptedRestoreFirst(t *testing.T) {
	s, pool, _ := newTestStore(t)
	interruptedRestore(t, s, pool)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	// The outcome of the backup does not matter, so this needs no pg_dump.
	_ = NewBackupWorker(s).Work(t.Context(), &river.Job[BackupArgs]{JobRow: &rivertype.JobRow{}, Args: BackupArgs{BackupID: id}})
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Errorf("fenced = %v, err %v; the backup ran while the site was still stopped", fenced, err)
	}
}

// The restore still holds its lock when the backup asks for it.
func TestWaitingBackupFinishesARestoreInterruptedMeanwhile(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	restore, err := s.lockOps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(restore.release)
	defer release()
	interruptedRestore(t, s, pool)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = NewBackupWorker(s).Work(t.Context(), &river.Job[BackupArgs]{JobRow: &rivertype.JobRow{}, Args: BackupArgs{BackupID: id}})
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE l.locktype = 'advisory' AND NOT l.granted AND a.datname = current_database())`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the backup never waited for the lock")
		}
	}
	release()
	<-done
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Errorf("fenced = %v, err %v; the backup ran while the site was still stopped", fenced, err)
	}
}

func TestBackupDoesNotStartBeforeTheInterruptedRestoreIsFinished(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	s.restoring.Store(true)
	if err := NewBackupWorker(s).Work(t.Context(), &river.Job[BackupArgs]{JobRow: &rivertype.JobRow{}, Args: BackupArgs{BackupID: id}}); err == nil {
		t.Error("the backup ran beside a restore that is still stopping")
	}
	if b, err := s.Get(t.Context(), id); err != nil || b.Status != "failed" || b.StartedAt != nil {
		t.Errorf("backup = %+v, err %v; want failed without a start", b, err)
	}
	// The refused job leaves the lock free.
	s.restoring.Store(false)
	lock, err := s.lockOps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lock.release()
}

func TestRecoveryBehindThisServersOwnBackupSaysSo(t *testing.T) {
	s, pool, _ := newTestStore(t)
	logs := captureLogs(t)
	lock, err := s.lockOps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	interruptedRestore(t, s, pool)
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "event=backups.recover_waiting") {
		t.Error("nothing logged while the site stays stopped behind this server's backup")
	}
}

func TestRecoverSkipsAQueueThatNoLongerExists(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO river_queue (name) VALUES ('fence_gone') ON CONFLICT (name) DO UPDATE SET paused_at = NULL`); err != nil {
		t.Fatal(err)
	}
	interruptedRestore(t, s, pool)
	if _, err := pool.Exec(t.Context(), `DELETE FROM river_queue WHERE name = 'fence_gone'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Errorf("Recover: %v", err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Errorf("fenced = %v, err %v after recovery", fenced, err)
	}
}

// silentDatabase returns a pool on the same database, and a func after which
// the database's answers no longer arrive.
func silentDatabase(t *testing.T, pool *pgxpool.Pool) (*pgxpool.Pool, func()) {
	t.Helper()
	cfg := pool.Config()
	var silent atomic.Bool
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		database, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		client, relay := net.Pipe()
		go func() { _, _ = io.Copy(database, relay); _ = database.Close() }()
		go func() {
			buf := make([]byte, 32<<10)
			for {
				n, err := database.Read(buf)
				if n > 0 && !silent.Load() {
					_, _ = relay.Write(buf[:n])
				}
				if err != nil {
					_ = relay.Close()
					return
				}
			}
		}()
		return client, nil
	}
	relayed, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(relayed.Close)
	return relayed, func() { silent.Store(true) }
}

func TestRecoverGivesUpOnASilentDatabase(t *testing.T) {
	before := recoverTimeout
	recoverTimeout = 300 * time.Millisecond
	t.Cleanup(func() { recoverTimeout = before })
	s, pool, _ := newTestStore(t)
	relayed, silence := silentDatabase(t, pool)
	s.pool = relayed
	if err := s.Recover(t.Context()); err != nil {
		t.Fatalf("Recover while the database answers: %v", err)
	}
	silence()
	done := make(chan error, 1)
	go func() { done <- s.Recover(t.Context()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Recover succeeded without an answer from the database")
		}
	case <-time.After(5 * time.Second):
		t.Error("Recover still waiting 5s after the database fell silent")
	}
}
