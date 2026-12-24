package backups

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/storage"
)

func queueBackupRow(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func queueDrillRow(t *testing.T, pool *pgxpool.Pool, backupID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id) VALUES ($1, 'drill', $2)`, id, backupID); err != nil {
		t.Fatal(err)
	}
	return id
}

func workBackup(ctx context.Context, s *Store, id uuid.UUID) error {
	return NewBackupWorker(s).Work(ctx, &river.Job[BackupArgs]{JobRow: &rivertype.JobRow{}, Args: BackupArgs{BackupID: id}})
}

func workRun(ctx context.Context, s *Store, id uuid.UUID) error {
	return NewRunWorker(s).Work(ctx, &river.Job[RunArgs]{JobRow: &rivertype.JobRow{}, Args: RunArgs{RunID: id}})
}

func pingLockOften(t *testing.T) {
	ping := lockPing
	lockPing = 200 * time.Millisecond
	t.Cleanup(func() { lockPing = ping })
}

func TestLosingTheLockStopsTheTool(t *testing.T) {
	pingLockOften(t)
	const lostLock = " stopped because it lost its lock on the database"
	for _, tc := range []struct {
		kind, tool, table string
		work              func(context.Context, *Store, uuid.UUID) error
	}{
		{"backup", "pg_dump", "backups", workBackup},
		{"drill", "pg_restore", "restore_drills", workRun},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			var id uuid.UUID
			if tc.kind == "drill" {
				id = queueDrillRow(t, pool, backUp(t, s, pool))
			} else {
				id = queueBackupRow(t, pool)
			}
			bin := t.TempDir()
			started := filepath.Join(bin, "started")
			if err := os.WriteFile(filepath.Join(bin, tc.tool), []byte("#!/bin/sh\n: > '"+started+"'\nexec sleep 30\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- tc.work(ctx, s, id) }()
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s never started", tc.tool)
				}
			}
			if _, err := pool.Exec(t.Context(), `SELECT `+endLockSession); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Error("the job succeeded without its lock")
				}
			case <-time.After(5 * time.Second):
				t.Errorf("%s still running 5s after the %s lost its lock", tc.tool, tc.kind)
				cancel()
				t.Log(<-done)
			}
			cancel()
			var status, reason string
			if err := pool.QueryRow(t.Context(), `SELECT status, error FROM `+tc.table+` WHERE id = $1`, id).Scan(&status, &reason); err != nil {
				t.Fatal(err)
			}
			if want := "the " + tc.kind + lostLock; status != "failed" || reason != want {
				t.Errorf("%s = %q, %q; want failed, %q", tc.kind, status, reason, want)
			}
		})
	}
}

// interruptedStorage calls meanwhile before each Put and Open.
type interruptedStorage struct {
	storage.Driver
	meanwhile func(context.Context)
}

func (d interruptedStorage) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	d.meanwhile(ctx)
	return d.Driver.Put(ctx, key, r, size, mime)
}

func (d interruptedStorage) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	d.meanwhile(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d.Driver.Open(ctx, key)
}

// loseLock returns a func that ends the lock's session, lets recovery finish
// when recovered is set, and waits until the job's context ends when noticed is.
func loseLock(t *testing.T, s *Store, pool *pgxpool.Pool, recovered, noticed bool) func(context.Context) {
	return func(ctx context.Context) {
		if _, err := pool.Exec(t.Context(), `SELECT `+endLockSession); err != nil {
			t.Error(err)
		}
		if recovered {
			// PostgreSQL drops the lock a moment after the session is told to end.
			if _, err := pool.Exec(t.Context(), `SELECT pg_advisory_xact_lock($1)`, opsLockKey); err != nil {
				t.Error(err)
			}
			// Another server recovers, with the storage that no test interrupts.
			if err := NewStore(pool, s.jobs, s.cfg.Media, s.cfg).Recover(t.Context()); err != nil {
				t.Error(err)
			}
		}
		if !noticed {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("the job goes on 5s after it lost its lock")
		}
	}
}

func TestBackupWithoutItsLockKeepsRecoverysStatus(t *testing.T) {
	pingLockOften(t)
	for _, tc := range []struct {
		name    string
		noticed bool
		work    func(context.Context, *Store, uuid.UUID) error
	}{
		{"noticed", true, workBackup},
		{"not noticed yet", false, func(ctx context.Context, s *Store, id uuid.UUID) error { return runBackup(ctx, s, id) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireTools(t)
			s, pool, _ := newTestStore(t)
			files := s.driver
			s.driver = interruptedStorage{files, loseLock(t, s, pool, true, tc.noticed)}
			id := queueBackupRow(t, pool)
			if err := tc.work(t.Context(), s, id); err == nil {
				t.Error("the backup job succeeded without its lock")
			}
			b, err := s.Get(t.Context(), id)
			if err != nil || b.Status != "failed" || b.Error != "the backup stopped before it finished" {
				t.Errorf("backup = %q, %q, err %v; want what recovery wrote", b.Status, b.Error, err)
			}
			f, err := files.Open(t.Context(), "backups/"+id.String()+".dump")
			if err == nil {
				_ = f.Close()
			}
			if !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("open the failed backup's file: %v, want not found", err)
			}
		})
	}
}

// Nothing marks a queued run failed when the next job takes the lock over, so
// the job that lost it must not start the run after that.
func TestJobWithoutItsLockCannotStart(t *testing.T) {
	for _, tc := range []struct {
		table string
		start func(context.Context, opsLock, uuid.UUID) error
	}{
		{"backups", func(ctx context.Context, lock opsLock, id uuid.UUID) error {
			_, err := startBackup(ctx, lock.conn, id)
			return err
		}},
		{"restore_drills", func(ctx context.Context, lock opsLock, id uuid.UUID) error {
			_, _, err := startRun(ctx, lock.conn, id)
			return err
		}},
	} {
		t.Run(tc.table, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			id := queueBackupRow(t, pool)
			if tc.table == "restore_drills" {
				id = queueDrillRow(t, pool, id)
			}
			lock, err := s.lockOps(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer lock.release()
			loseLock(t, s, pool, true, false)(t.Context())
			if err := tc.start(t.Context(), lock, id); err == nil {
				t.Error("the job started without its lock")
			}
			var status string
			if err := pool.QueryRow(t.Context(), `SELECT status FROM `+tc.table+` WHERE id = $1`, id).Scan(&status); err != nil || status != "queued" {
				t.Errorf("status = %q, %v, want queued", status, err)
			}
		})
	}
}

// stoppedAfterPut calls stop once the file is stored.
type stoppedAfterPut struct {
	storage.Driver
	stop func(context.Context)
}

func (d stoppedAfterPut) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	err := d.Driver.Put(ctx, key, r, size, mime)
	d.stop(ctx)
	return err
}

func TestBackupStoppedAfterItsFileIsStoredNamesTheFile(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	ctx, stop := context.WithCancel(t.Context())
	s.driver = stoppedAfterPut{s.driver, func(context.Context) { stop() }}
	id := queueBackupRow(t, pool)
	if err := runBackup(ctx, s, id); err != nil {
		t.Error(err)
	}
	var status, key string
	if err := pool.QueryRow(t.Context(), `SELECT status, file_key FROM backups WHERE id = $1`, id).Scan(&status, &key); err != nil {
		t.Fatal(err)
	}
	if status != "succeeded" || key == "" {
		t.Errorf("backup = %q with file %q, want succeeded and the stored file", status, key)
	}
}

func TestBackupThatIsNotRecordedLeavesNoFile(t *testing.T) {
	pingLockOften(t)
	for _, tc := range []struct {
		name, reason string
		prepare      func(*testing.T, *Store, *pgxpool.Pool)
	}{
		{"the lock is lost and recovery has not run", "the backup stopped because it lost its lock on the database", func(t *testing.T, s *Store, pool *pgxpool.Pool) {
			s.driver = stoppedAfterPut{s.driver, loseLock(t, s, pool, false, true)}
		}},
		{"the database refuses the update", "backup failed", func(t *testing.T, _ *Store, pool *pgxpool.Pool) {
			if _, err := pool.Exec(t.Context(), `ALTER TABLE backups ADD CONSTRAINT refuse_success CHECK (status <> 'succeeded')`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := pool.Exec(context.Background(), `ALTER TABLE backups DROP CONSTRAINT refuse_success`); err != nil {
					t.Error(err)
				}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireTools(t)
			s, pool, _ := newTestStore(t)
			files := s.driver
			tc.prepare(t, s, pool)
			id := queueBackupRow(t, pool)
			if err := workBackup(t.Context(), s, id); err == nil {
				t.Error("the backup job succeeded")
			}
			b, err := s.Get(t.Context(), id)
			if err != nil || b.Status != "failed" || b.Error != tc.reason {
				t.Errorf("backup = %q, %q, err %v; want failed, %q", b.Status, b.Error, err, tc.reason)
			}
			f, err := files.Open(t.Context(), "backups/"+id.String()+".dump")
			if err == nil {
				_ = f.Close()
			}
			if !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("open the failed backup's file: %v, want not found", err)
			}
		})
	}
}

// The drill loses its lock while it reads the one media file, which is there.
func TestDrillWithoutItsLockReportsNoProblems(t *testing.T) {
	pingLockOften(t)
	for _, tc := range []struct {
		name, reason string
		recovered    bool
	}{
		{"after recovery", "the job stopped before it finished", true},
		{"before recovery", "the drill stopped because it lost its lock on the database", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			if err := s.cfg.Media.Put(t.Context(), "drill.png", strings.NewReader("x"), 1, "image/png"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
				VALUES ($1, 'drill.png', 'drill.png', 'image/png', 1, '')`, uuid.New()); err != nil {
				t.Fatal(err)
			}
			id := queueDrillRow(t, pool, backUp(t, s, pool))
			s.cfg.Media = interruptedStorage{s.cfg.Media, loseLock(t, s, pool, tc.recovered, true)}
			if err := workRun(t.Context(), s, id); err == nil {
				t.Error("the drill job succeeded without its lock")
			}
			run, err := s.GetRun(t.Context(), id)
			if err != nil || run.Status != "failed" || run.Error != tc.reason || len(run.Problems) != 0 {
				t.Errorf("drill = %q, %q, %d problems, err %v; want failed, %q", run.Status, run.Error, len(run.Problems), err, tc.reason)
			}
		})
	}
}
