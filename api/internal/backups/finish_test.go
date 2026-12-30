package backups

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// addSession inserts an open session and returns its cookie value.
func addSession(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	token := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))
	hash := auth.HashToken(token)
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 day')`, uuid.New(), testdb.User(t, pool, "administrator"), hash[:]); err != nil {
		t.Fatal(err)
	}
	return token
}

func countSessions(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func runBackup(ctx context.Context, s *Store, id uuid.UUID) error {
	if _, err := startBackup(ctx, s.pool, id); err != nil {
		return err
	}
	return s.writeBackup(ctx, id)
}

func backUp(t *testing.T, s *Store, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	requireTools(t)
	if problem := ToolsProblem(t.Context(), pool); problem != "" {
		t.Skip(problem)
	}
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	if err := runBackup(t.Context(), s, id); err != nil {
		t.Fatalf("backup: %v", err)
	}
	return id
}

func runRestore(t *testing.T, s *Store, pool *pgxpool.Pool, backupID uuid.UUID) (uuid.UUID, error) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id) VALUES ($1, 'restore', $2)`, id, backupID); err != nil {
		t.Fatal(err)
	}
	return id, NewRunWorker(s).Work(t.Context(), &river.Job[RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   RunArgs{RunID: id, Force: true},
	})
}

// keepRecovering runs KeepRecovering until the test ends.
func keepRecovering(t *testing.T, s *Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.KeepRecovering(ctx, 20*time.Millisecond, func(error) {})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("KeepRecovering did not stop with its context")
		}
	})
}

func waitForOpenSite(t *testing.T, s *Store, pool *pgxpool.Pool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		fenced, err := s.Fenced(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !fenced && !maintenanceOn(t, pool) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("restore not finished: fenced %v, maintenance %v", fenced, maintenanceOn(t, pool))
		}
	}
}

func TestRestoreStaysFencedUntilEveryoneIsSignedOut(t *testing.T) {
	s, pool, _ := newTestStore(t)
	// Signing out fails once the restore has started to replace the database.
	// The backup holds the trigger too, so pg_restore brings it back.
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_refuse_sign_out() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM public.restore_drills WHERE progress >= 60) THEN
				RAISE EXCEPTION 'sign-out refused';
			END IF;
			RETURN NULL;
		END $$;
		CREATE OR REPLACE TRIGGER test_refuse_sign_out BEFORE DELETE ON admin_sessions
			FOR EACH STATEMENT EXECUTE FUNCTION test_refuse_sign_out()`); err != nil {
		t.Fatal(err)
	}
	dropTrigger := func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_refuse_sign_out() CASCADE`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(dropTrigger)
	token := addSession(t, pool)
	users := auth.NewStore(pool)
	if _, _, err := users.ResolveSession(t.Context(), token); err != nil {
		t.Fatalf("session before the backup: %v", err)
	}
	backupID := backUp(t, s, pool)

	runID, err := runRestore(t, s, pool, backupID)
	if n := countSessions(t, pool); n != 1 {
		t.Fatalf("sessions after pg_restore = %d, want the backup's one", n)
	}
	if _, _, rerr := users.ResolveSession(t.Context(), token); rerr == nil {
		t.Error("a session from the backup is accepted before everyone was signed out")
	}
	if fenced, ferr := s.Fenced(t.Context()); ferr != nil || !fenced {
		t.Errorf("fenced = %v, err %v after the sign-out failed; want the fence to stay up", fenced, ferr)
	}
	run, gerr := s.GetRun(t.Context(), runID)
	if gerr != nil || err == nil || run.Status != "failed" || !strings.Contains(run.Error, "the backup was restored, but") {
		t.Errorf("run = %+v, job error %v, err %v; want failed and named as restored", run, err, gerr)
	}
	if t.Failed() {
		return
	}

	dropTrigger()
	keepRecovering(t, s)
	waitForOpenSite(t, s, pool)
	if n := countSessions(t, pool); n != 0 {
		t.Errorf("sessions once the fence is lifted = %d, want 0", n)
	}
	if _, _, err := users.ResolveSession(t.Context(), token); err == nil {
		t.Error("a session from the backup is accepted after the restore finished")
	}
}

func TestRecoverKeepsSessionsWhenNothingWasRestored(t *testing.T) {
	s, pool, _ := newTestStore(t)
	token := addSession(t, pool)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, maintenance_before) VALUES ($1, 'restore', 'running', false)`, id); err != nil {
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
	if _, _, err := auth.NewStore(pool).ResolveSession(t.Context(), token); err != nil {
		t.Fatalf("session after a restore refused before it began: %v", err)
	}
}

// syncBuffer collects log lines written from another goroutine.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	logs := &syncBuffer{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return logs
}

func TestRecoveryWaitsForTheOperationsLockAndSaysSo(t *testing.T) {
	reportQuietLocksAtOnce(t)
	s, pool, site := newTestStore(t)
	logs := captureLogs(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, maintenance_before) VALUES ($1, 'restore', 'running', false)`, id); err != nil {
		t.Fatal(err)
	}
	turnMaintenanceOn(t, pool, site)
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatal(err)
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

	const waiting = "event=backups.recover_waiting"
	if err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logs.String(), waiting); n != 1 {
		t.Errorf("Recover logged %d waiting lines while a fenced run's lock was held, want 1", n)
	}
	keepRecovering(t, s)
	for deadline := time.Now().Add(10 * time.Second); strings.Count(logs.String(), waiting) < 3; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no further attempts while the lock was held; log:\n%s", logs)
		}
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || !fenced {
		t.Fatalf("fenced = %v, err %v while the lock was held, want true", fenced, err)
	}

	endSession()
	waitForOpenSite(t, s, pool)
}

func TestRecoverIsQuietDuringAHealthyRestore(t *testing.T) {
	ping, quiet := lockPing, lockQuiet
	lockPing, lockQuiet = 500*time.Millisecond, 2*time.Second
	t.Cleanup(func() { lockPing, lockQuiet = ping, quiet })
	s, pool, _ := newTestStore(t)
	otherServer := NewStore(pool, s.jobs, s.driver, s.cfg)
	logs := captureLogs(t)
	lock, err := s.lockOps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, 'restore', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	watched, stopWatching := lock.watch(t.Context())
	defer stopWatching()
	// Without the watcher the lock's session would count as quiet by then.
	time.Sleep(lockQuiet + 500*time.Millisecond)
	for _, server := range []*Store{s, otherServer} {
		if err := server.recoverUnfinished(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if logs.String() != "" {
		t.Errorf("logged during a healthy restore:\n%s", logs)
	}
	if fenced, err := s.Fenced(t.Context()); err != nil || !fenced {
		t.Errorf("fenced = %v, err %v; recovery ended a running restore", fenced, err)
	}
	if run, err := s.GetRun(t.Context(), id); err != nil || run.Status != "running" {
		t.Errorf("run = %q, err %v; want it still running", run.Status, err)
	}
	if err := context.Cause(watched); err != nil {
		t.Errorf("the restore was stopped: %v", err)
	}
}

func TestRestoreLeavesPurgeGenerationsAlone(t *testing.T) {
	s, pool, _ := newTestStore(t)
	backupID := backUp(t, s, pool)
	if _, err := pool.Exec(t.Context(), `UPDATE purge_generation_state SET generation = generation + 40`); err != nil {
		t.Fatal(err)
	}
	if _, err := deploy.RecordPurge(t.Context(), pool, "entry:after-backup"); err != nil {
		t.Fatal(err)
	}
	before, err := deploy.LatestPurgeGeneration(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runRestore(t, s, pool, backupID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	after, err := deploy.LatestPurgeGeneration(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Errorf("purge generation after the restore = %d, want the restore's own purge past %d", after, before)
	}
	purges, err := deploy.ReadPurgeGenerations(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(purges, deploy.PurgeGeneration{Tag: "entry:after-backup", Generation: before}) {
		t.Errorf("purges after the restore = %+v, want entry:after-backup still at %d", purges, before)
	}
}

func TestABackupLeavesOutTemporaryTablesOfOtherSessions(t *testing.T) {
	s, pool, _ := newTestStore(t)
	other, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if _, err := other.Exec(t.Context(), `CREATE TEMP TABLE test_other_session AS SELECT 1 AS n`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = other.Exec(context.Background(), `DROP TABLE pg_temp.test_other_session`) }()

	backUp(t, s, pool)
}
