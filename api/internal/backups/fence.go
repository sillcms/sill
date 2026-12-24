package backups

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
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

// lockPing is how often a job checks the session that holds its operations
// lock, and how long one check may take. A variable so that tests can shorten
// it.
var lockPing = 5 * time.Second

// lockQuiet is how long the operations lock's session must have been silent
// before Recover reports it: a healthy restore uses it every lockPing. A
// variable so that tests can shorten it.
var lockQuiet = 30 * time.Second

var errLockLost = errors.New("the database session that holds the operations lock ended")

// opsLock is the database session that holds the operations lock. PostgreSQL
// drops the lock when the session ends, so a statement that succeeds on the
// session proves that the lock is still held. pid is the session's server
// process, as pg_locks names it.
type opsLock struct {
	conn *pgxpool.Conn
	pid  int32
}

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

// nameLostLock returns err with the lost operations lock as its reason when
// that is what caused err or ended ctx, a context from watch.
func nameLostLock(ctx context.Context, kind string, err error) error {
	if lost := context.Cause(ctx); err != nil && (errors.Is(lost, errLockLost) || errors.Is(err, errLockLost)) {
		return stageError{"the " + kind + " stopped because it lost its lock on the database", errors.Join(lost, err)}
	}
	return err
}

// lockOps waits for the operations lock and then finishes an interrupted
// restore, which would otherwise keep the site stopped for as long as the job
// that asks for the lock runs. The order matters: the restore can be
// interrupted while this waits. The job does not start when the lock is lost
// meanwhile.
func (s *Store) lockOps(ctx context.Context) (opsLock, error) {
	conn, err := db.LockSession(ctx, s.pool, opsLockKey)
	if err != nil {
		return opsLock{}, err
	}
	lock := opsLock{conn: conn}
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&lock.pid); err != nil {
		lock.release()
		return opsLock{}, err
	}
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
// job on those queues runs and no transaction older than the fence is open. It
// returns errLockLost for a run that recovery has marked failed.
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
		tag, err := tx.Exec(ctx, `UPDATE restore_drills SET fenced = true, paused_queues = $2
			WHERE id = $1 AND status = 'running'`, id, names)
		if err == nil && tag.RowsAffected() == 0 {
			err = errLockLost
		}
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

// stageRestoring is the stage of a run that replaces the site's database.
const stageRestoring = "restoring"

// ReadsStopped reports, from memory, whether a restore replaces the database, so
// that the API refuses reads too. A read holds one table while it waits for the
// next, and enough of them can keep the restore from getting the tables.
func (s *Store) ReadsStopped() bool { return s.readsStopped.Load() }

// stopReads makes every server refuse reads before run id replaces the database.
// This server does at once. The others look for a restore before each heartbeat
// and report the time of that look once they have acted on it, see refresh. So
// stopReads waits until each reports a look from after the stage was set, or has
// been silent for so long that it no longer counts as running.
func (s *Store) stopReads(ctx context.Context, id uuid.UUID) error {
	s.readsStopped.Store(true)
	if err := s.stage(ctx, id, stageRestoring, 60); err != nil {
		return err
	}
	var since time.Time
	if err := s.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&since); err != nil {
		return err
	}
	for {
		var behind int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM server_heartbeats
			WHERE id <> $1 AND last_seen <= $2 AND last_seen > now() - make_interval(secs => $3)`,
			s.instance, since, heartbeatFresh.Seconds()).Scan(&behind); err != nil {
			return err
		}
		if behind == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// acceptReads ends stopReads for run id on this server, unless another server's
// restore, which this one may already have confirmed to, replaces the database by
// now. Without an answer the next heartbeat decides.
func (s *Store) acceptReads(ctx context.Context, id uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), heartbeatTimeout)
	defer cancel()
	s.readsMu.Lock()
	defer s.readsMu.Unlock()
	_, another, err := s.lookForRestore(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "reads stay refused until the next heartbeat", "event", "backups.accept_reads_failed", "err", err)
		return
	}
	s.readsStopped.Store(another)
}

// lookForRestore reports whether a run other than except replaces the database,
// and when it looked.
func (s *Store) lookForRestore(ctx context.Context, except uuid.UUID) (looked time.Time, replacing bool, err error) {
	// now() is older than what the statement sees.
	err = s.pool.QueryRow(ctx, `SELECT now(), EXISTS (SELECT 1 FROM restore_drills
		WHERE fenced AND status = 'running' AND stage = $1 AND id <> $2)`, stageRestoring, except).Scan(&looked, &replacing)
	return looked, replacing, err
}

// liftFence is the only way a write fence comes down, for the restore that
// raised it and for Recover alike. It undoes what the restore changed for the
// site: it resumes the queues it paused, lifts the fence and puts maintenance
// mode back.
//
// All of it is one transaction on the session that holds the operations lock,
// so a run that lost its lock changes nothing. Once the restore may have
// replaced the database, the same transaction signs everyone out, so the fence
// stays up until that has worked. A failure leaves everything for Recover.
func (s *Store) liftFence(ctx context.Context, lock opsLock, id uuid.UUID) error {
	// Another server can still run a restore that lost its lock. The caller has
	// the lock and its own replaceDatabase, if any, has ended.
	if err := endRestoreSessions(ctx, lock.conn, restoreSession); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, lock.conn, func(tx pgx.Tx) error {
		// The session has no lock limit of its own, and ending the wait with ctx
		// would end the session.
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '10s'`); err != nil {
			return err
		}
		var signOut bool
		var paused []string
		var maintenanceBefore *bool
		if err := tx.QueryRow(ctx, `SELECT fenced AND pre_restore_backup IS NOT NULL, paused_queues, maintenance_before
			FROM restore_drills WHERE id = $1 FOR UPDATE`, id).Scan(&signOut, &paused, &maintenanceBefore); err != nil {
			return err
		}
		if signOut {
			// The backup's sessions are in the table. auth refuses sessions under
			// the same condition, so none of them works before it is deleted.
			if _, err := tx.Exec(ctx, signOutSQL); err != nil {
				return err
			}
		}
		// Another restore that is unfinished keeps the site stopped and puts it
		// back later. The older of the two knows the site from before both. It can
		// have stopped before it raised a fence, so it gets this one's.
		handedOver, err := tx.Exec(ctx, `UPDATE restore_drills o SET fenced = o.fenced OR r.fenced,
				paused_queues = o.paused_queues || r.paused_queues,
				maintenance_before = CASE WHEN r.created_at < o.created_at
					THEN coalesce(r.maintenance_before, o.maintenance_before)
					ELSE coalesce(o.maintenance_before, r.maintenance_before) END
			FROM restore_drills r WHERE r.id = $1 AND o.id = (SELECT id FROM restore_drills
				WHERE id <> $1 AND (`+unfinishedRestore+`) ORDER BY created_at LIMIT 1)`, id)
		if err != nil {
			return err
		}
		if handedOver.RowsAffected() > 0 {
			// The setting can be the restored backup's.
			if err := s.cfg.Maintenance.SetMaintenanceTx(ctx, tx, true); err != nil {
				return err
			}
		} else {
			for _, name := range paused {
				// River deletes the row of a queue no server works on any more.
				if err := s.jobs.QueueResumeTx(ctx, tx, name, nil); err != nil && !errors.Is(err, rivertype.ErrNotFound) {
					return err
				}
			}
			if maintenanceBefore != nil {
				if err := s.cfg.Maintenance.SetMaintenanceTx(ctx, tx, *maintenanceBefore); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE restore_drills SET fenced = false, paused_queues = '{}', maintenance_before = NULL
			WHERE id = $1`, id)
		return err
	})
}

// unfinishedRestore matches a run whose liftFence has not completed.
const unfinishedRestore = `fenced OR maintenance_before IS NOT NULL OR cardinality(paused_queues) > 0`

// restoreSession starts the application name of the session that replaces the
// site's database; the run's id follows.
const restoreSession = "cms-restore-"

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
// otherwise every run still marked running was abandoned. A restore it cannot
// finish, or a leftover it cannot delete, is logged, not returned.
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
	if err := s.finishAbandoned(ctx, opsLock{conn: conn}); err != nil {
		return err
	}
	deleteUnfinishedDumps(ctx, s.cfg.Dir)
	return dropScratchDatabases(ctx, conn)
}

// finishAbandoned marks every run still marked running as failed and lifts the
// fence of every unfinished restore. One whose fence cannot be lifted keeps the
// site stopped, but nothing else waits for it. The caller holds lock and has not
// marked its own run as running yet. Everything runs on the lock's session: a
// caller that lost the lock must not touch the run of the job that has it now.
func (s *Store) finishAbandoned(ctx context.Context, lock opsLock) error {
	// A restore that still replaces the database holds its run's row.
	if err := endRestoreSessions(ctx, lock.conn, restoreSession); err != nil {
		return err
	}
	// Marked before the fence comes down: a restore that lost its lock and is
	// still stopping can raise it only while its run is marked running.
	if err := pgx.BeginFunc(ctx, lock.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE restore_drills
			SET status = 'failed', result = 'failed', error = 'the job stopped before it finished', finished_at = now()
			WHERE status = 'running'`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE backups
			SET status = 'failed', error = 'the backup stopped before it finished', finished_at = now()
			WHERE status = 'running' RETURNING id`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			f, err := s.driver.Open(ctx, backupKey(id))
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err == nil {
				_ = f.Close()
			}
			// A stored file is complete, and in a recovered or copied database it
			// can be a good backup of the site this one was taken from. It stays as
			// long as any other, also when it could not be opened.
			if _, err := tx.Exec(ctx, `UPDATE backups SET file_key = $2, expires_at = now() + make_interval(secs => $3)
				WHERE id = $1`, id, backupKey(id), s.cfg.Retention.Seconds()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	rows, err := lock.conn.Query(ctx, `SELECT id FROM restore_drills WHERE `+unfinishedRestore+` ORDER BY created_at`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.liftFence(ctx, lock, id); err != nil {
			if lock.conn.Conn().IsClosed() {
				return err
			}
			logFenceNotLifted(ctx, id, err)
		}
	}
	return nil
}

func logFenceNotLifted(ctx context.Context, id uuid.UUID, err error) {
	slog.ErrorContext(ctx, "restore fence not lifted", "event", "backups.unfence_failed", "run_id", id, "err", err)
}

// scratchDatabase names the database drill id restores into.
func scratchDatabase(id uuid.UUID) string { return "cms_drill_" + hex.EncodeToString(id[:8]) }

// scratchMark is the SQL for the comment on every database that this site's
// drills create. The record is on the database, not on the drill's row, because
// a row can be lost while the database stays. Another site on the same server
// has another oid.
const scratchMark = `'Sill restore drill of database ' || (SELECT oid FROM pg_database WHERE datname = current_database())`

// createScratchDatabase creates a drill's database with scratchMark on it.
// CREATE DATABASE cannot be part of a transaction. Sent as one batch, the server
// runs both statements even if this process dies in between.
func (s *Store) createScratchDatabase(ctx context.Context, name string) error {
	return s.pool.AcquireFunc(ctx, func(conn *pgxpool.Conn) error {
		var mark string
		if err := conn.QueryRow(ctx, `SELECT `+scratchMark).Scan(&mark); err != nil {
			return err
		}
		database := pgx.Identifier{name}.Sanitize()
		var batch pgconn.Batch
		batch.ExecParams(`CREATE DATABASE `+database, nil, nil, nil, nil)
		// COMMENT takes no parameters; mark is fixed text and a number.
		batch.ExecParams(`COMMENT ON DATABASE `+database+` IS '`+mark+`'`, nil, nil, nil, nil)
		_, err := conn.Conn().PgConn().ExecBatch(ctx, &batch).ReadAll()
		return err
	})
}

// dropScratchDatabases drops the databases that this site's drills created and
// left behind, when their server stopped or the drop failed. conn holds the
// operations lock, so no drill is running. Without FORCE, a database that is
// still in use stays until the next recovery.
func dropScratchDatabases(ctx context.Context, conn *pgxpool.Conn) error {
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database
		WHERE starts_with(datname, 'cms_drill_') AND shobj_description(oid, 'pg_database') = `+scratchMark)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()); err != nil {
			logScratchNotDropped(ctx, name, err)
		}
	}
	return nil
}

func logScratchNotDropped(ctx context.Context, name string, err error) {
	slog.ErrorContext(ctx, "drop drill database failed", "event", "backups.drill_drop_failed", "database", name, "err", err)
}

// unfinishedDump is the os.CreateTemp pattern for a dump outside the backup
// storage. deleteUnfinishedDumps deletes by this name, so it is one that nobody
// gives a file of their own.
const unfinishedDump = ".sill-unfinished-*.dump"

var (
	unfinishedDumpName = regexp.MustCompile(`^\.sill-unfinished-[0-9]+\.dump$`)
	// storage.Local writes a file under such a name until it is complete.
	unfinishedUploadName = regexp.MustCompile(`^\.upload-[0-9]+$`)
)

// deleteUnfinishedDumps deletes the copies of the database that a killed server
// left in the temporary directory and in backupDir. The caller holds the
// operations lock. A job that lost it can still be writing, so files younger
// than any job can run stay.
func deleteUnfinishedDumps(ctx context.Context, backupDir string) {
	// Both can be the same directory.
	for _, left := range []struct {
		dir  string
		name *regexp.Regexp
	}{
		{os.TempDir(), unfinishedDumpName},
		{filepath.Dir(filepath.Join(backupDir, backupKey(uuid.Nil))), unfinishedUploadName},
	} {
		files, err := os.ReadDir(left.dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logDumpNotDeleted(ctx, left.dir, err)
		}
		for _, f := range files {
			if !left.name.MatchString(f.Name()) {
				continue
			}
			info, err := f.Info()
			if err == nil && (!info.Mode().IsRegular() || time.Since(info.ModTime()) < abandonedAfter) {
				continue
			}
			if err == nil {
				err = os.Remove(filepath.Join(left.dir, f.Name()))
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				logDumpNotDeleted(ctx, left.dir, err)
			}
		}
	}
}

func logDumpNotDeleted(ctx context.Context, dir string, err error) {
	slog.ErrorContext(ctx, "delete unfinished dump failed", "event", "backups.unfinished_dump_delete_failed", "dir", dir, "err", err)
}

// endRestoreSessions ends the sessions of replaceDatabase whose application
// name starts with name and waits until they are gone. A session outlives a
// psql that was killed or lost its network for as long as it waits for a lock.
func endRestoreSessions(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, name string) error {
	for {
		var running int
		if err := q.QueryRow(ctx, `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
			WHERE datname = current_database() AND starts_with(application_name, $1)`, name).Scan(&running); err != nil {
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
// long as it runs. Those keep the lock's session as busy as a restore does, but
// lockOps has marked every earlier restore failed before they start.
func (s *Store) reportWaiting(ctx context.Context) error {
	var waiting bool
	// pg_locks splits a bigint advisory key over classid and objid.
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE fenced AND (status <> 'running'
		OR NOT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE l.locktype = 'advisory' AND l.granted AND a.datname = current_database()
				AND l.objsubid = 1 AND (l.classid::bigint << 32) | l.objid::bigint = $1
				AND a.state_change > clock_timestamp() - make_interval(secs => $2))))`,
		opsLockKey, lockQuiet.Seconds()).Scan(&waiting)
	if err == nil && waiting {
		slog.WarnContext(ctx, "restore not finished: a backup, a drill or a stopped server holds the backup lock", "event", "backups.recover_waiting")
	}
	return err
}
