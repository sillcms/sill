package backups

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// opsLockKey names the session advisory lock a backup, drill or restore holds
// while it runs, so only one runs at a time across every server. A session
// that dies releases it, which is how Recover knows a run was abandoned.
const opsLockKey int64 = 0x636d735f62616b

// fenceWait bounds how long a restore waits for running jobs and open
// transactions to finish once writes are fenced off.
const fenceWait = 5 * time.Minute

// lockOps waits for the operations lock. release closes the session instead
// of returning it to the pool, which drops the lock even if unlocking fails.
func (s *Store) lockOps(ctx context.Context) (release func(), err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, opsLockKey); err != nil {
		closeSession(conn)
		return nil, err
	}
	return func() { closeSession(conn) }, nil
}

func closeSession(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = conn.Hijack().Close(ctx) // closing the session is the unlock; nothing else to do on error
}

// ErrFenced refuses a write while a restore runs.
var ErrFenced = errors.New("a backup is being restored")

// AdmitWrite admits one API write, or returns ErrFenced while a restore runs.
// The caller calls release when the request has finished, so a restore waits
// for every write this server admitted before the fence went up.
func (s *Store) AdmitWrite(ctx context.Context) (release func(), err error) {
	s.gate.RLock()
	fenced, err := s.Fenced(ctx)
	if err != nil || fenced {
		s.gate.RUnlock()
		if err == nil {
			err = ErrFenced
		}
		return nil, err
	}
	return s.gate.RUnlock, nil
}

// Fenced reports whether a restore is holding writes off.
func (s *Store) Fenced(ctx context.Context) (bool, error) {
	var fenced bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE fenced)`).Scan(&fenced)
	return fenced, err
}

// fence stops writes before a restore: the API refuses them while the run is
// fenced, every other River queue is paused, and fence then waits until no
// job on those queues runs and no transaction older than the fence is open.
func (s *Store) fence(ctx context.Context, id uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, serverMembershipLockKey); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT name FROM river_queue WHERE name <> $1 AND paused_at IS NULL ORDER BY name`, Queue)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := s.jobs.QueuePauseTx(ctx, tx, name, nil); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE restore_drills SET fenced = true, paused_queues = $2 WHERE id = $1`, id, names)
		return err
	})
	if err != nil {
		return stageError{"could not stop writes", err}
	}
	deadline := time.Now().Add(fenceWait)
	// Writes admitted before the fence finish first; any write that reaches
	// AdmitWrite from now on sees the fence and is refused.
	for !s.gate.TryLock() {
		if time.Now().After(deadline) {
			return stageError{"other work did not finish in time; nothing was restored", errors.New("admitted writes did not finish")}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	s.gate.Unlock()
	var since time.Time
	if err := s.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&since); err != nil {
		return err
	}
	for {
		var busy int
		if err := s.pool.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM river_job WHERE state = 'running' AND queue <> $1
					AND attempted_at > now() - interval '1 hour')
				+ (SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()
					AND backend_type = 'client backend' AND xact_start < $2)`, Queue, since).Scan(&busy); err != nil {
			return err
		}
		if busy == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return stageError{"other work did not finish in time; nothing was restored", errors.New("fence wait timed out")}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// unfence undoes what a restore changed for the site: it resumes the queues
// it paused, lifts the write fence and puts maintenance mode back. Each step
// can run again, so a crash part way leaves the rest for Recover.
func (s *Store) unfence(ctx context.Context, id uuid.UUID) error {
	var maintenanceBefore *bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var paused []string
		if err := tx.QueryRow(ctx, `SELECT paused_queues, maintenance_before FROM restore_drills WHERE id = $1 FOR UPDATE`, id).
			Scan(&paused, &maintenanceBefore); err != nil {
			return err
		}
		for _, name := range paused {
			if err := s.jobs.QueueResumeTx(ctx, tx, name, nil); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE restore_drills SET fenced = false, paused_queues = '{}' WHERE id = $1`, id)
		return err
	})
	if err != nil || maintenanceBefore == nil {
		return err
	}
	if _, err := s.cfg.Maintenance.SetMaintenance(ctx, *maintenanceBefore); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE restore_drills SET maintenance_before = NULL WHERE id = $1`, id)
	return err
}

// Recover cleans up after runs whose server stopped mid-run. It does nothing
// while any backup, drill or restore holds the operations lock; otherwise
// every run still marked running was abandoned.
func (s *Store) Recover(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer closeSession(conn)
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, opsLockKey).Scan(&locked); err != nil || !locked {
		return err
	}
	// A restore that stopped may have committed and left the backup's
	// sessions in place; signing everyone out again is safe either way.
	if _, err := s.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE EXISTS (SELECT 1 FROM restore_drills
		WHERE kind = 'restore' AND (status = 'running' OR fenced OR maintenance_before IS NOT NULL))`); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM restore_drills
		WHERE fenced OR maintenance_before IS NOT NULL OR cardinality(paused_queues) > 0`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.unfence(ctx, id); err != nil {
			return err
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE restore_drills
		SET status = 'failed', result = 'failed', error = 'the job stopped before it finished', finished_at = now()
		WHERE status = 'running'`); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE backups
		SET status = 'failed', error = 'the backup stopped before it finished', finished_at = now()
		WHERE status = 'running'`)
	return err
}
