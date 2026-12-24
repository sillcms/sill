package backups

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func newTestStore(t *testing.T) (*Store, *pgxpool.Pool, *settings.Store) {
	t.Helper()
	pool := testdb.Open(t)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := settings.NewStore(pool, &testdb.Notifier{})
	return NewStore(pool, jobs, driver, Config{Retention: time.Hour, Media: driver, Maintenance: site}), pool, site
}

func maintenanceOn(t *testing.T, pool *pgxpool.Pool) bool {
	t.Helper()
	var on bool
	if err := pool.QueryRow(t.Context(), `SELECT coalesce((SELECT maintenance_mode FROM site_settings), false)`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	return on
}

func turnMaintenanceOn(t *testing.T, pool *pgxpool.Pool, site *settings.Store) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return site.SetMaintenanceTx(t.Context(), tx, true)
	}); err != nil {
		t.Fatal(err)
	}
}

func holdOpsLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.CloseSession(conn) })
	if _, err := conn.Exec(t.Context(), `SELECT pg_advisory_lock($1)`, opsLockKey); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverUndoesTheFenceOfACrashedRestore(t *testing.T) {
	s, pool, site := newTestStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO river_queue (name) VALUES ('fence_test') ON CONFLICT (name) DO UPDATE SET paused_at = NULL`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM river_queue WHERE name = 'fence_test'`) })
	// A restore records the backup it takes first before it replaces anything.
	id, preID := uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status) VALUES ($1, 'pre_restore', 'succeeded')`, preID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, maintenance_before, pre_restore_backup)
		VALUES ($1, 'restore', 'running', false, $2)`, id, preID); err != nil {
		t.Fatal(err)
	}
	turnMaintenanceOn(t, pool, site)
	// A session restored from the backup, left behind when the server died
	// before signing everyone out.
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, 'h', now() + interval '1 day')`, uuid.New(), testdb.User(t, pool, "administrator")); err != nil {
		t.Fatal(err)
	}
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatalf("fence: %v", err)
	}
	var paused bool
	if err := pool.QueryRow(t.Context(), `SELECT paused_at IS NOT NULL FROM river_queue WHERE name = 'fence_test'`).Scan(&paused); err != nil || !paused {
		t.Fatalf("queue paused = %v, err %v", paused, err)
	}

	// The worker that set the fence still holds the lock: nothing to recover.
	holdCtx, release := context.WithCancel(t.Context())
	conn, err := pool.Acquire(holdCtx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(holdCtx, `SELECT pg_advisory_lock($1)`, opsLockKey); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fenced, _ := s.Fenced(t.Context()); !fenced || !maintenanceOn(t, pool) {
		t.Fatalf("Recover changed a run whose worker holds the lock: fenced %v, maintenance %v", fenced, maintenanceOn(t, pool))
	}

	// The worker's session dies with its server.
	db.CloseSession(conn)
	release()
	// PostgreSQL drops the lock a moment after the connection closes.
	if _, err := pool.Exec(t.Context(), `SELECT pg_advisory_xact_lock($1)`, opsLockKey); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	fenced, err := s.Fenced(t.Context())
	if err != nil || fenced || maintenanceOn(t, pool) {
		t.Fatalf("after recovery: fenced %v, maintenance %v, err %v", fenced, maintenanceOn(t, pool), err)
	}
	var sessions int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions after recovery = %d, err %v; want 0", sessions, err)
	}
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status || '/' || (paused_at IS NULL)::text FROM restore_drills, river_queue
		WHERE restore_drills.id = $1 AND river_queue.name = 'fence_test'`, id).Scan(&status); err != nil || status != "failed/true" {
		t.Fatalf("run status / queue resumed = %q, err %v", status, err)
	}
}

func TestBackupWaitsForTheOperationsLock(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	holdOpsLock(t, pool)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	err := NewBackupWorker(s).Work(ctx, &river.Job[BackupArgs]{JobRow: &rivertype.JobRow{}, Args: BackupArgs{BackupID: id}})
	if err == nil {
		t.Fatal("backup ran while another operation held the lock")
	}
	b, gerr := s.Get(t.Context(), id)
	if gerr != nil || b.Status != "failed" || b.Error != lockWaitFailed {
		t.Fatalf("backup = %+v, err %v; want failed while waiting for the lock", b, gerr)
	}
}

func TestOnlyOneBackupCanBeQueued(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if problem := ToolsProblem(t.Context(), pool); problem != "" {
		t.Skip(problem)
	}
	errs := make(chan error, 5)
	for range 5 {
		go func() {
			_, err := s.Create(t.Context(), uuid.Nil)
			errs <- err
		}()
	}
	created := 0
	for range 5 {
		err := <-errs
		switch {
		case err == nil:
			created++
		case !errors.Is(err, ErrBackupRunning):
			t.Errorf("Create: %v", err)
		}
	}
	if created != 1 {
		t.Fatalf("%d backups queued at once, want 1", created)
	}
}

func TestFenceWaitsForWritesAdmittedBeforeIt(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, 'restore', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Recover(context.Background()) })
	release, err := s.AdmitWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.fence(t.Context(), id) }()
	for deadline := time.Now().Add(10 * time.Second); ; {
		fenced, err := s.Fenced(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if fenced {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fence never went up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := s.AdmitWrite(t.Context()); !errors.Is(err, ErrFenced) {
		t.Fatalf("write arriving during the fence: err = %v, want ErrFenced", err)
	}
	select {
	case err := <-done:
		t.Fatalf("fence returned (%v) while an admitted write was still running", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("fence: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fence still waiting after the admitted write finished")
	}
}

// Recovery can mark a run failed while the restore that lost its lock is still
// on its way to stopping the site.
func TestRunThatRecoveryFinishedCannotStopTheSite(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, 'restore', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.stopVisitors(t.Context(), id); !errors.Is(err, errLockLost) {
		t.Errorf("stopVisitors = %v, want errLockLost", err)
	}
	if maintenanceOn(t, pool) {
		t.Error("a finished run turned maintenance mode on")
	}
	if err := s.fence(t.Context(), id); !errors.Is(err, errLockLost) {
		t.Errorf("fence = %v, want errLockLost", err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced {
		t.Errorf("fenced = %v, err %v; a finished run raised the fence", fenced, err)
	}
}

// hookedMaintenance calls before ahead of each change of maintenance mode.
type hookedMaintenance struct {
	MaintenanceSwitch
	before func()
}

func (m hookedMaintenance) SetMaintenanceTx(ctx context.Context, tx pgx.Tx, on bool) error {
	m.before()
	return m.MaintenanceSwitch.SetMaintenanceTx(ctx, tx, on)
}

func TestRecoveryWithoutItsLockLeavesMaintenanceModeOn(t *testing.T) {
	s, pool, site := newTestStore(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, maintenance_before) VALUES ($1, 'restore', 'running', false)`, id); err != nil {
		t.Fatal(err)
	}
	turnMaintenanceOn(t, pool, site)
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	s.cfg.Maintenance = hookedMaintenance{site, func() {
		loseLock(t, s, pool, false, false)(t.Context())
		if _, err := pool.Exec(t.Context(), `SELECT pg_advisory_xact_lock($1)`, opsLockKey); err != nil {
			t.Error(err)
		}
	}}
	if err := s.Recover(t.Context()); err == nil {
		t.Error("recovery finished without its lock")
	}
	if !maintenanceOn(t, pool) {
		t.Error("recovery turned maintenance mode off after it lost its lock")
	}
	s.cfg.Maintenance = site
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced || maintenanceOn(t, pool) {
		t.Errorf("fenced = %v, maintenance %v, err %v after the next recovery", fenced, maintenanceOn(t, pool), err)
	}
}

func TestStuckRestoreBlocksNothingElse(t *testing.T) {
	for _, stuck := range []string{"the older one", "the newer one"} {
		t.Run(stuck, func(t *testing.T) {
			s, pool, site := newTestStore(t)
			logs := captureLogs(t)
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO river_queue (name) VALUES ('fence_test') ON CONFLICT (name) DO UPDATE SET paused_at = NULL`)
			// The newer restore found the site already stopped by the older one.
			older := interruptedRestore(t, s, pool)
			newer := interruptedRestore(t, s, pool)
			exec(`UPDATE restore_drills SET maintenance_before = (id = $1)`, newer)
			turnMaintenanceOn(t, pool, site)
			stuckID, otherID := older, newer
			if stuck == "the newer one" {
				stuckID, otherID = newer, older
			}
			exec(`CREATE OR REPLACE FUNCTION test_stuck() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'stuck'; END $$;
				CREATE OR REPLACE TRIGGER test_stuck BEFORE UPDATE ON restore_drills FOR EACH ROW
					WHEN (OLD.fenced AND NOT NEW.fenced AND OLD.id = '` + stuckID.String() + `') EXECUTE FUNCTION test_stuck()`)
			unstick := func() {
				if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_stuck() CASCADE`); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() {
				unstick()
				_, _ = pool.Exec(context.Background(), `DELETE FROM river_queue WHERE name = 'fence_test'`)
			})
			fenced := func(id uuid.UUID) (up bool) {
				t.Helper()
				if err := pool.QueryRow(t.Context(), `SELECT fenced FROM restore_drills WHERE id = $1`, id).Scan(&up); err != nil {
					t.Fatal(err)
				}
				return up
			}
			queuePaused := func() (paused bool) {
				t.Helper()
				if err := pool.QueryRow(t.Context(), `SELECT paused_at IS NOT NULL FROM river_queue WHERE name = 'fence_test'`).Scan(&paused); err != nil {
					t.Fatal(err)
				}
				return paused
			}

			lock, err := s.lockOps(t.Context())
			if err != nil {
				t.Fatalf("a job cannot start behind the stuck restore: %v", err)
			}
			id := queueBackupRow(t, pool)
			if started, err := startBackup(t.Context(), lock.conn, id); err != nil || !started {
				t.Errorf("start a backup behind the stuck restore: %v, %v", started, err)
			}
			lock.release()
			if fenced(otherID) || !fenced(stuckID) {
				t.Errorf("fenced: the stuck restore %v, the other %v; want only the stuck one", fenced(stuckID), fenced(otherID))
			}
			if !maintenanceOn(t, pool) || !queuePaused() {
				t.Errorf("maintenance %v, queue paused %v; the site opened behind the stuck restore", maintenanceOn(t, pool), queuePaused())
			}
			if !strings.Contains(logs.String(), "run_id="+stuckID.String()) || strings.Contains(logs.String(), "run_id="+otherID.String()) {
				t.Errorf("log does not name the stuck restore alone:\n%s", logs)
			}

			unstick()
			if err := s.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			if fenced(stuckID) || maintenanceOn(t, pool) || queuePaused() {
				t.Errorf("fenced %v, maintenance %v, queue paused %v after the stuck restore was finished", fenced(stuckID), maintenanceOn(t, pool), queuePaused())
			}
		})
	}
}

// The older restore stopped between maintenance mode and its fence.
func TestSiteStaysStoppedBehindARestoreThatStoppedEarly(t *testing.T) {
	s, pool, _ := newTestStore(t)
	captureLogs(t)
	older := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, maintenance_before, created_at)
		VALUES ($1, 'restore', 'failed', false, now() - interval '1 hour')`, older); err != nil {
		t.Fatal(err)
	}
	newer := interruptedRestore(t, s, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE restore_drills SET maintenance_before = true WHERE id = $1`, newer); err != nil {
		t.Fatal(err)
	}
	// The backup that the newer one restored has maintenance mode off.
	if maintenanceOn(t, pool) {
		t.Fatal("maintenance mode is on before the test starts")
	}
	if _, err := pool.Exec(t.Context(), `CREATE OR REPLACE FUNCTION test_stuck() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'stuck'; END $$;
		CREATE OR REPLACE TRIGGER test_stuck BEFORE UPDATE ON restore_drills FOR EACH ROW
			WHEN (NEW.maintenance_before IS NULL AND OLD.id = '`+older.String()+`') EXECUTE FUNCTION test_stuck()`); err != nil {
		t.Fatal(err)
	}
	unstick := func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_stuck() CASCADE`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(unstick)

	for range 2 {
		if err := s.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AdmitWrite(t.Context()); !errors.Is(err, ErrFenced) {
			t.Fatalf("a write behind the unfinished restore: err = %v, want ErrFenced", err)
		}
		if !maintenanceOn(t, pool) {
			t.Fatal("visitors get the site behind the unfinished restore")
		}
	}
	unstick()
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || fenced || maintenanceOn(t, pool) {
		t.Errorf("fenced = %v, maintenance %v, err %v once the older restore is finished", fenced, maintenanceOn(t, pool), err)
	}
}

func databaseExists(t *testing.T, pool *pgxpool.Pool, name string) (exists bool) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func createDatabase(t *testing.T, pool *pgxpool.Pool, name string) {
	t.Helper()
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := pool.Exec(t.Context(), `CREATE DATABASE `+quoted); err != nil {
		t.Fatal(err)
	}
	dropLater(t, pool, name)
}

func dropLater(t *testing.T, pool *pgxpool.Pool, name string) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()); err != nil {
			t.Error(err)
		}
	})
}

func TestRecoveryDropsOnlyDatabasesThisSitesDrillsCreated(t *testing.T) {
	s, pool, _ := newTestStore(t)
	run := func(kind, status string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, $2, $3)`, id, kind, status); err != nil {
			t.Fatal(err)
		}
		return id
	}
	databases := map[string]bool{} // whether recovery keeps it
	for _, id := range []uuid.UUID{run("drill", "running"), run("drill", "failed"), uuid.New()} {
		name := scratchDatabase(id)
		if err := s.createScratchDatabase(t.Context(), name); err != nil {
			t.Fatal(err)
		}
		dropLater(t, pool, name)
		databases[name] = false
	}
	for _, id := range []uuid.UUID{run("drill", "running"), run("drill", "failed"), run("restore", "failed"), uuid.New()} {
		createDatabase(t, pool, scratchDatabase(id))
		databases[scratchDatabase(id)] = true
	}
	otherSites := scratchDatabase(uuid.New())
	createDatabase(t, pool, otherSites)
	if _, err := pool.Exec(t.Context(), `COMMENT ON DATABASE `+otherSites+` IS 'Sill restore drill of database 1'`); err != nil {
		t.Fatal(err)
	}
	databases[otherSites] = true

	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, kept := range databases {
		if exists := databaseExists(t, pool, name); exists != kept {
			t.Errorf("%s exists = %v after recovery, want %v", name, exists, kept)
		}
	}
}

func TestDatabaseWithADrillsNameSurvivesTheDrill(t *testing.T) {
	s, pool, _ := newTestStore(t)
	id := queueDrillRow(t, pool, backUp(t, s, pool))
	name := scratchDatabase(id)
	createDatabase(t, pool, name)
	if err := workRun(t.Context(), s, id); err == nil {
		t.Error("the drill ran in a database that it did not create")
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !databaseExists(t, pool, name) {
		t.Error("recovery dropped a database that the drill did not create")
	}
}

// dumpNames records the names under which a backup writes its unfinished files.
type dumpNames struct {
	storage.Driver
	dir          string
	temp, upload string
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func (d *dumpNames) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if f, ok := r.(*os.File); ok {
		d.temp = f.Name()
	}
	return d.Driver.Put(ctx, key, readerFunc(func(p []byte) (int, error) {
		if found, _ := filepath.Glob(filepath.Join(d.dir, "backups", ".upload-*")); len(found) == 1 {
			d.upload = found[0]
		}
		return r.Read(p)
	}), size, mime)
}

func TestRecoveryDeletesTheDumpsAKilledServerLeft(t *testing.T) {
	t.Run("in two directories", func(t *testing.T) {
		recoveryDeletesUnfinishedDumps(t, t.TempDir(), t.TempDir())
	})
	t.Run("with the backups as the temporary directory", func(t *testing.T) {
		dir := t.TempDir()
		recoveryDeletesUnfinishedDumps(t, filepath.Join(dir, "backups"), dir)
	})
}

func recoveryDeletesUnfinishedDumps(t *testing.T, temp, dir string) {
	s, pool, _ := newTestStore(t)
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temp)
	local, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := &dumpNames{Driver: local, dir: dir}
	s.driver, s.cfg.Dir = names, dir
	backupID := backUp(t, s, pool)
	_, fetched, err := s.fetch(t.Context(), backupID)
	if err != nil {
		t.Fatal(err)
	}
	if names.temp == "" || names.upload == "" {
		t.Fatalf("unfinished files = %+v, want both names", names)
	}

	old := time.Now().Add(-abandonedAfter - time.Minute)
	write := func(path string, modified time.Time) string {
		t.Helper()
		if err := os.WriteFile(path, []byte("dump"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sibling := func(path, name string) string { return filepath.Join(filepath.Dir(path), name) }
	left := []string{write(names.temp, old), write(names.upload, old), write(fetched, old)}
	kept := []string{
		write(sibling(names.temp, ".sill-unfinished-1.dump"), time.Now()),
		write(sibling(names.upload, ".upload-1"), time.Now()),
		write(sibling(names.temp, "backup-20261208.dump"), old),
		write(sibling(names.temp, ".sill-unfinished-mine.dump"), old),
		write(sibling(names.upload, backupID.String()+".dump"), old),
	}
	exists := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}

	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	endSession := sync.OnceFunc(func() { db.CloseSession(conn) })
	t.Cleanup(endSession)
	if _, err := conn.Exec(t.Context(), `SELECT pg_advisory_lock($1)`, opsLockKey); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range left {
		if !exists(path) {
			t.Errorf("%s was deleted while a job held the operations lock", filepath.Base(path))
		}
	}
	endSession()
	if _, err := pool.Exec(t.Context(), `SELECT pg_advisory_xact_lock($1)`, opsLockKey); err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range left {
		if exists(path) {
			t.Errorf("%s of a killed server is still there", filepath.Base(path))
		}
	}
	for _, path := range kept {
		if !exists(path) {
			t.Errorf("recovery deleted %s", filepath.Base(path))
		}
	}
}
