package backups

import (
	"context"
	"errors"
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
	// testdb keeps views between tests.
	if _, err := pool.Exec(t.Context(), `DROP VIEW IF EXISTS `+restoreGuard); err != nil {
		t.Fatal(err)
	}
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
	if _, err := site.SetMaintenance(t.Context(), true); err != nil {
		t.Fatal(err)
	}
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
