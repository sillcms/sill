package backups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// opsLockKey names the session advisory lock a backup, drill or restore holds
// while it runs, so only one runs at a time across every server. A session
// that dies releases it, which is how Recover knows a run was abandoned.
const opsLockKey int64 = 0x636d735f62616b

// fenceWait bounds how long a restore waits for running jobs and open
// transactions to finish once writes are fenced off.
const fenceWait = 5 * time.Minute

// RecoverInterval is how often a running server looks for a restore that did
// not finish.
const RecoverInterval = time.Minute

// recoverTimeout bounds one recovery, so a database connection that stopped
// answering holds up neither the server's start nor the retries. A variable so
// that tests can shorten it.
var recoverTimeout = time.Minute

// lockPing is how often a restore checks the session that holds its operations
// lock, and how long one check may take.
const lockPing = 5 * time.Second

// lockQuiet is how long the operations lock's session must have been silent
// before Recover reports it: a healthy restore uses it every lockPing. A
// variable so that tests can shorten it.
var lockQuiet = 30 * time.Second

var errLockLost = errors.New("the database session that holds the operations lock ended")

// opsLock is the database session that holds the operations lock. PostgreSQL
// drops the lock when the session ends, so a statement that succeeds on the
// session proves that the lock is still held.
type opsLock struct{ conn *pgxpool.Conn }

func (l opsLock) release() { db.CloseSession(l.conn) }

// watch returns a context that ends, with errLockLost as its cause, when the
// lock's session does. Its checks also keep the session from reaching an idle
// limit. The session is the watcher's until stop returns.
func (l opsLock) watch(ctx context.Context) (watched context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			// Nothing notifies this session: the wait ends early only when
			// PostgreSQL closes it, and the ping then fails.
			wait, cancelWait := context.WithTimeout(ctx, lockPing)
			_, _ = l.conn.Conn().WaitForNotification(wait)
			cancelWait()
			if ctx.Err() != nil {
				return
			}
			// pgx closes a connection whose query is cancelled, so the ping
			// does not end with ctx.
			ping, cancelPing := context.WithTimeout(context.WithoutCancel(ctx), lockPing)
			err := l.conn.Ping(ping)
			cancelPing()
			if err != nil {
				cancel(fmt.Errorf("%w: %w", errLockLost, err))
				return
			}
		}
	}()
	return ctx, func() {
		cancel(nil)
		<-done
	}
}

// lockOps waits for the operations lock and then finishes an interrupted
// restore, which would otherwise keep the site stopped for as long as the job
// that asks for the lock runs. The order matters: the restore can be
// interrupted while this waits. The job does not start when that fails.
func (s *Store) lockOps(ctx context.Context) (opsLock, error) {
	conn, err := db.LockSession(ctx, s.pool, opsLockKey)
	if err != nil {
		return opsLock{}, err
	}
	lock := opsLock{conn}
	cleanup, cancel := context.WithTimeout(ctx, recoverTimeout)
	defer cancel()
	if s.restoring.Load() {
		err = errors.New("a restore that lost its lock is still stopping on this server")
	} else {
		err = s.finishAbandoned(cleanup, lock)
	}
	if err != nil {
		lock.release()
		return opsLock{}, fmt.Errorf("finish the interrupted restore: %w", err)
	}
	return lock, nil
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

// liftFence is the only way a write fence comes down, for the restore that
// raised it and for Recover alike. It undoes what the restore changed for the
// site: it resumes the queues it paused, lifts the fence and puts maintenance
// mode back.
//
// The transaction that lifts the fence runs on the session that holds the
// operations lock, so a run that lost its lock cannot lift one. Once the
// restore may have replaced the database, the same transaction signs everyone
// out, so the fence stays up until that has worked. Each step can run again,
// so a failure part way leaves the rest for Recover.
func (s *Store) liftFence(ctx context.Context, lock opsLock, id uuid.UUID) error {
	if err := stopRestores(ctx, lock); err != nil {
		return err
	}
	var maintenanceBefore *bool
	err := pgx.BeginFunc(ctx, lock.conn, func(tx pgx.Tx) error {
		// The backup's sessions are in the table. auth refuses sessions under
		// the same condition, so none of them works before it is deleted.
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE EXISTS (SELECT 1 FROM restore_drills
			WHERE id = $1 AND fenced AND pre_restore_backup IS NOT NULL)`, id); err != nil {
			return err
		}
		var paused []string
		if err := tx.QueryRow(ctx, `SELECT paused_queues, maintenance_before FROM restore_drills WHERE id = $1 FOR UPDATE`, id).
			Scan(&paused, &maintenanceBefore); err != nil {
			return err
		}
		for _, name := range paused {
			// River deletes the row of a queue no server works on any more.
			if err := s.jobs.QueueResumeTx(ctx, tx, name, nil); err != nil && !errors.Is(err, rivertype.ErrNotFound) {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `CREATE OR REPLACE VIEW `+restoreGuard+` AS SELECT 1 AS guard FROM site_settings`); err != nil {
			return err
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

// unfinishedRestore matches a run whose liftFence has not completed.
const unfinishedRestore = `fenced OR maintenance_before IS NOT NULL OR cardinality(paused_queues) > 0`

// restoreSession is the application name of the pg_restore that replaces the
// site's database.
const restoreSession = "cms-restore"

// restoreGuard is a view on a table every restore replaces. pg_restore cannot
// drop that table while the view is there, so its transaction fails. The view
// goes up in the transaction that lifts the fence, and only allowRestore takes
// it down: an interrupted restore that connects late cannot replace a database
// that accepts writes again. A backup that holds the view restores without it,
// see skippedOnRestore.
const restoreGuard = "restore_drills_guard"

// KeepRecovering runs Recover every interval while a restore is unfinished or
// a run is marked running, until ctx ends. report gets the error of each attempt that failed.
func (s *Store) KeepRecovering(ctx context.Context, interval time.Duration, report func(error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		if err := s.recoverUnfinished(ctx); err != nil && ctx.Err() == nil {
			report(err)
		}
	}
}

func (s *Store) recoverUnfinished(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, recoverTimeout)
	defer cancel()
	var unfinished bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE status = 'running' OR `+unfinishedRestore+`)
			OR EXISTS (SELECT 1 FROM backups WHERE status = 'running')`).
		Scan(&unfinished); err != nil || !unfinished {
		return err
	}
	return s.Recover(ctx)
}

// Recover cleans up after runs whose server stopped mid-run, and finishes a
// restore whose liftFence failed. It changes nothing while any backup, drill or
// restore holds the operations lock, or while this server still runs a restore;
// otherwise every run still marked running was abandoned.
func (s *Store) Recover(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, recoverTimeout)
	defer cancel()
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer db.CloseSession(conn)
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, opsLockKey).Scan(&locked); err != nil {
		return err
	}
	// Read after the attempt: with the lock in hand no new restore can start,
	// and one that lost the lock may still have pg_restore running.
	if s.restoring.Load() {
		return nil
	}
	if !locked {
		return s.reportWaiting(ctx)
	}
	return s.finishAbandoned(ctx, opsLock{conn})
}

// finishAbandoned lifts the fence of every unfinished restore and marks every
// run still marked running as failed. The caller holds lock and has not marked
// its own run as running yet. Everything runs on the lock's session: a caller that lost the lock must not
// touch the run of the job that has it now.
func (s *Store) finishAbandoned(ctx context.Context, lock opsLock) error {
	rows, err := lock.conn.Query(ctx, `SELECT id FROM restore_drills WHERE `+unfinishedRestore)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.liftFence(ctx, lock, id); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, lock.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE restore_drills
			SET status = 'failed', result = 'failed', error = 'the job stopped before it finished', finished_at = now()
			WHERE status = 'running'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE backups
			SET status = 'failed', error = 'the backup stopped before it finished', finished_at = now()
			WHERE status = 'running'`)
		return err
	})
}

// allowRestore takes restoreGuard down for run id, while its fence is up. The
// row lock orders it with liftFence: once recovery has lifted the fence, a run
// that lost its lock cannot take the view down again.
func (s *Store) allowRestore(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var fenced bool
		if err := tx.QueryRow(ctx, `SELECT fenced FROM restore_drills WHERE id = $1 FOR UPDATE`, id).Scan(&fenced); err != nil {
			return err
		}
		if !fenced {
			return errLockLost
		}
		_, err := tx.Exec(ctx, `DROP VIEW IF EXISTS `+restoreGuard)
		return err
	})
}

// stopRestores ends the pg_restore of a restore that lost its lock and waits
// until it is gone. Another server can still run it; restoreGuard stops one
// that has not connected yet. The caller holds lock and its own pg_restore, if
// any, has ended.
func stopRestores(ctx context.Context, lock opsLock) error {
	for {
		var running int
		if err := lock.conn.QueryRow(ctx, `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1`, restoreSession).Scan(&running); err != nil {
			return err
		}
		if running == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// reportWaiting logs that a fenced site waits for the operations lock, unless a
// healthy restore holds it. PostgreSQL can keep the lock of a server that died
// until it notices the lost connection, and a backup or drill keeps it for as
// long as it runs.
func (s *Store) reportWaiting(ctx context.Context) error {
	var waiting bool
	// pg_locks splits a bigint advisory key over classid and objid.
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE fenced)
		AND NOT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE l.locktype = 'advisory' AND l.granted AND a.datname = current_database()
				AND l.objsubid = 1 AND (l.classid::bigint << 32) | l.objid::bigint = $1
				AND a.state_change > clock_timestamp() - make_interval(secs => $2))`,
		opsLockKey, lockQuiet.Seconds()).Scan(&waiting)
	if err == nil && waiting {
		slog.WarnContext(ctx, "restore not finished: a backup, a drill or a stopped server holds the backup lock", "event", "backups.recover_waiting")
	}
	return err
}
