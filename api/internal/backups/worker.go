package backups

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// BackupArgs is the River job that writes one backup.
type BackupArgs struct {
	BackupID uuid.UUID `json:"backup_id"`
}

func (BackupArgs) Kind() string { return "backup" }

// A failed backup is not retried: the admin or the next scheduled run starts
// a new one.
func (BackupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 1}
}

// RunArgs is the River job that runs one restore drill or restore.
type RunArgs struct {
	RunID uuid.UUID `json:"run_id"`
	// Force restores while other API servers are running.
	Force bool `json:"force,omitempty"`
}

func (RunArgs) Kind() string { return "backup_restore_run" }

// A restore is never retried on its own: a second attempt would run after
// the site changed under the first one.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 1}
}

const lockWaitFailed = "gave up waiting for another backup, drill or restore to finish"

// stageError carries the failure reason shown to admins; the cause is logged.
type stageError struct {
	reason string
	err    error
}

func (e stageError) Error() string { return e.reason + ": " + e.err.Error() }
func (e stageError) Unwrap() error { return e.err }

func reasonFor(err error, fallback string) string {
	if te, ok := errors.AsType[*toolError](err); ok && te.noSpace() {
		return "backup storage is full"
	}
	if errors.Is(err, syscall.ENOSPC) {
		return "backup storage is full"
	}
	if se, ok := errors.AsType[stageError](err); ok {
		return se.reason
	}
	return fallback
}

type BackupWorker struct {
	river.WorkerDefaults[BackupArgs]
	store *Store
}

func NewBackupWorker(s *Store) *BackupWorker { return &BackupWorker{store: s} }

func (w *BackupWorker) Timeout(*river.Job[BackupArgs]) time.Duration { return 2 * time.Hour }

func (w *BackupWorker) Work(ctx context.Context, job *river.Job[BackupArgs]) error {
	lock, err := w.store.lockOps(ctx)
	started := false
	if err == nil {
		defer lock.release()
		started, err = startBackup(ctx, lock.conn, job.Args.BackupID)
	}
	if err != nil {
		// The job is not retried, so the row must not stay queued.
		_, _ = w.store.pool.Exec(context.WithoutCancel(ctx), `UPDATE backups
			SET status = 'failed', error = $2, finished_at = now() WHERE id = $1 AND status = 'queued'`, job.Args.BackupID, lockWaitFailed)
		notifyBackup(context.WithoutCancel(ctx), w.store.pool, job.Args.BackupID, "failed")
		return err
	}
	if !started {
		return nil
	}
	ctx, stopWatching := lock.watch(ctx)
	defer stopWatching()
	return w.store.writeBackup(ctx, job.Args.BackupID)
}

// startBackup marks backup id running and reports false when it already
// finished. It runs on the session that holds the operations lock: a job that
// lost the lock must not start after the next job marked the unfinished ones
// failed, because nothing would stop it from recording success.
func startBackup(ctx context.Context, lock querier, id uuid.UUID) (bool, error) {
	err := lock.QueryRow(ctx, `UPDATE backups SET status = 'running', started_at = now(), progress = 10, error = ''
		WHERE id = $1 AND status IN ('queued', 'running') RETURNING id`, id).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// writeBackup writes backup id, which is marked running. A backup that lost its
// operations lock keeps the status recovery gave it.
func (s *Store) writeBackup(ctx context.Context, id uuid.UUID) error {
	notifyBackup(ctx, s.pool, id, "running")
	key, size, versions, counts, err := s.dump(ctx, id)
	if err != nil {
		err = nameLostLock(ctx, "backup", err)
		reason := reasonFor(err, "backup failed")
		if _, uerr := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE backups
			SET status = 'failed', error = $2, finished_at = now() WHERE id = $1 AND status = 'running'`, id, reason); uerr != nil {
			return fmt.Errorf("record backup failure: %w (after %w)", uerr, err)
		}
		notifyBackup(context.WithoutCancel(ctx), s.pool, id, "failed")
		return stageError{reason, err}
	}
	// The file is stored and complete. A job that is told to stop now still
	// records it, unless it stops because it lost the lock.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoverTimeout)
	defer cancel()
	err = nameLostLock(ctx, "backup", ctx.Err())
	if !errors.Is(err, errLockLost) {
		var tag pgconn.CommandTag
		tag, err = s.pool.Exec(recordCtx, `UPDATE backups
			SET status = 'succeeded', progress = 100, file_key = $2, size_bytes = $3, schema_versions = $4,
				schema_version = coalesce((SELECT max(v) FROM unnest($4::bigint[]) v), 0), table_counts = $5,
				finished_at = now(), expires_at = now() + make_interval(secs => $6)
			WHERE id = $1 AND status = 'running'`, id, key, size, versions, counts, s.cfg.Retention.Seconds())
		if err == nil && tag.RowsAffected() == 0 {
			err = errLockLost
		}
	}
	if err != nil {
		return s.dropUnrecorded(ctx, id, key, err)
	}
	notifyBackup(recordCtx, s.pool, id, "succeeded")
	return nil
}

// dropUnrecorded deletes the stored file of a backup that cause kept from being
// recorded, because no row names the file. The database can have recorded the
// backup although cause says otherwise, so the row decides: marking it failed
// first keeps a late update from naming a deleted file.
func (s *Store) dropUnrecorded(ctx context.Context, id uuid.UUID, key string, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoverTimeout)
	defer cancel()
	reason := reasonFor(cause, "backup failed")
	tag, err := s.pool.Exec(ctx, `UPDATE backups SET status = 'failed', error = $2, finished_at = now()
		WHERE id = $1 AND status = 'running'`, id, reason)
	if err != nil {
		return fmt.Errorf("record backup failure: %w (after %w)", err, cause)
	}
	status := "failed"
	if tag.RowsAffected() == 0 {
		// Without a row nothing names the file.
		if err := s.pool.QueryRow(ctx, `SELECT status FROM backups WHERE id = $1`, id).Scan(&status); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("check backup: %w (after %w)", err, cause)
		}
	}
	notifyBackup(ctx, s.pool, id, status)
	if status == "succeeded" {
		return nil
	}
	if err := s.driver.Delete(ctx, key); err != nil {
		cause = errors.Join(cause, err)
	} else if _, err := s.pool.Exec(ctx, `UPDATE backups SET file_key = '' WHERE id = $1`, id); err != nil {
		// Recovery can have named the file on the row.
		cause = errors.Join(cause, err)
	}
	return stageError{reason, cause}
}

// backupKey names the file of backup id in the backup storage.
func backupKey(id uuid.UUID) string { return "backups/" + id.String() + ".dump" }

// dump runs pg_dump on a snapshot it also counts rows in, so a drill can
// compare the restored tables with exactly what the dump holds.
func (s *Store) dump(ctx context.Context, id uuid.UUID) (string, int64, []int64, map[string]int64, error) {
	tmp, err := os.CreateTemp("", unfinishedDump)
	if err != nil {
		return "", 0, nil, nil, stageError{"could not prepare the backup file", err}
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	var versions []int64
	var counts map[string]int64
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// This transaction sits idle while pg_dump runs.
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return err
		}
		var snapshot string
		if err := tx.QueryRow(ctx, `SELECT pg_export_snapshot()`).Scan(&snapshot); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, appliedMigrationsSQL).Scan(&versions); err != nil {
			return err
		}
		var err error
		if counts, err = countRows(ctx, tx); err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx, `UPDATE backups SET progress = 30 WHERE id = $1`, id); err != nil {
			return err
		}
		_, err = runTool(ctx, pgEnv(s.pool, s.pool.Config().ConnConfig.Database), "pg_dump",
			"--format=custom", "--compress=6", "--no-password", "--snapshot="+snapshot,
			"--exclude-table="+content.RestoreMarkerTable, "--file="+tmp.Name())
		if err != nil {
			return stageError{"pg_dump could not back up the database", err}
		}
		return nil
	})
	if err != nil {
		return "", 0, nil, nil, err
	}
	info, err := tmp.Stat()
	if err != nil {
		return "", 0, nil, nil, stageError{"could not prepare the backup file", err}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE backups SET progress = 80 WHERE id = $1`, id); err != nil {
		return "", 0, nil, nil, err
	}
	key := backupKey(id)
	if err := s.driver.Put(ctx, key, tmp, info.Size(), "application/octet-stream"); err != nil {
		return "", 0, nil, nil, stageError{"could not store the backup file", err}
	}
	return key, info.Size(), versions, counts, nil
}

// countRows counts the rows of every table outside the system schemas except
// the trash restore marker, which backups leave out. PostgreSQL reserves names
// that start with pg_ for system schemas; those of other sessions' temporary
// tables can't be read and go away at any time.
// The table names come from the catalog and are quoted, never from input.
func countRows(ctx context.Context, q querier) (map[string]int64, error) {
	rows, err := q.Query(ctx, `SELECT schemaname, tablename FROM pg_tables
		WHERE schemaname NOT LIKE 'pg\_%' AND schemaname <> 'information_schema' AND tablename <> $1 ORDER BY 1, 2`, content.RestoreMarkerTable)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Schema, Table string }])
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(names))
	for _, n := range names {
		var count int64
		if err := q.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{n.Schema, n.Table}.Sanitize()).Scan(&count); err != nil {
			return nil, err
		}
		counts[n.Schema+"."+n.Table] = count
	}
	return counts, nil
}

type RunWorker struct {
	river.WorkerDefaults[RunArgs]
	store *Store
}

func NewRunWorker(s *Store) *RunWorker { return &RunWorker{store: s} }

func (w *RunWorker) Timeout(*river.Job[RunArgs]) time.Duration { return 3 * time.Hour }

func (w *RunWorker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	s := w.store
	var kind string
	var backupID uuid.UUID
	lock, err := s.lockOps(ctx)
	if err == nil {
		defer lock.release()
		kind, backupID, err = startRun(ctx, lock.conn, job.Args.RunID)
	}
	if err != nil {
		// The job is not retried, so the row must not stay queued.
		_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE restore_drills
			SET status = 'failed', result = 'failed', error = $2, finished_at = now() WHERE id = $1 AND status = 'queued'`, job.Args.RunID, lockWaitFailed)
		notifyBackup(context.WithoutCancel(ctx), s.pool, job.Args.RunID, "failed")
		return err
	}
	if kind == "" {
		return nil
	}
	notifyBackup(ctx, s.pool, job.Args.RunID, "running")
	if kind == "drill" {
		watched, stopWatching := lock.watch(ctx)
		err = nameLostLock(watched, kind, s.drill(watched, job.Args.RunID, backupID))
		stopWatching()
	} else {
		// restore finishes before finishRun, so its deferred maintenance
		// switch has run when the run reads as finished.
		err = s.restore(ctx, lock, job.Args.RunID, backupID, job.Args.Force)
		if err == nil {
			return s.finishRun(ctx, job.Args.RunID, "passed", nil, 0, 0, nil, "")
		}
	}
	if err != nil {
		return s.finishRun(ctx, job.Args.RunID, "failed", nil, 0, 0, err, reasonFor(err, kind+" failed"))
	}
	return nil
}

// startRun marks a queued drill or restore running, on the session that holds the
// operations lock for the reason startBackup gives. The kind is empty when the
// run is no longer queued.
func startRun(ctx context.Context, lock querier, id uuid.UUID) (kind string, backupID uuid.UUID, err error) {
	// Delete refuses a backup a queued run uses, so backup_id is set here.
	err = lock.QueryRow(ctx, `UPDATE restore_drills SET status = 'running', started_at = now(), progress = 0
		WHERE id = $1 AND status = 'queued' RETURNING kind, backup_id`, id).Scan(&kind, &backupID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", uuid.Nil, nil
	}
	return kind, backupID, err
}

func (s *Store) stage(ctx context.Context, id uuid.UUID, stage string, progress int) error {
	_, err := s.pool.Exec(ctx, `UPDATE restore_drills SET stage = $2, progress = $3 WHERE id = $1`, id, stage, progress)
	return err
}

// finishRun records the outcome and returns cause, so River records a failed
// run's job as failed too, with the detail reason leaves out. A drill that lost
// its operations lock keeps the status recovery gave it; a restore replaces that
// with its own outcome, which says more.
func (s *Store) finishRun(ctx context.Context, id uuid.UUID, result string, problems []Problem, tables, files int, cause error, reason string) error {
	status := "succeeded"
	if result == "failed" {
		status = "failed"
	}
	if problems == nil {
		problems = []Problem{}
	}
	tag, err := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE restore_drills
		SET status = $2, result = $3, problems = $4, tables_checked = $5, files_checked = $6, error = $7,
			progress = 100, finished_at = now()
		WHERE id = $1 AND (status = 'running' OR kind = 'restore')`, id, status, result, problems, tables, files, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		status, cause = "failed", errors.Join(errLockLost, cause)
	}
	notifyBackup(context.WithoutCancel(ctx), s.pool, id, status)
	return cause
}

func notifyBackup(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, status string) {
	// Live UI hint; River must not retry a committed backup or drill transition on a notify error.
	_ = adminevents.Publish(ctx, pool, adminevents.Event{
		Type:   adminevents.TypeJobChanged,
		Kind:   adminevents.JobBackup,
		JobID:  id.String(),
		Status: status,
	})
}

// fetch copies a backup's file to a temporary file pg_restore can read. The
// caller removes it.
func (s *Store) fetch(ctx context.Context, backupID uuid.UUID) (Backup, string, error) {
	b, err := s.Get(ctx, backupID)
	if err != nil {
		return b, "", stageError{"the backup was deleted", err}
	}
	if !b.Downloadable {
		return b, "", stageError{"the backup file is missing or has expired", ErrExpired}
	}
	src, err := s.driver.Open(ctx, b.fileKey)
	if err != nil {
		return b, "", stageError{"the backup file is missing or has expired", err}
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp("", unfinishedDump)
	if err != nil {
		return b, "", stageError{"could not prepare the backup file", err}
	}
	defer func() { _ = tmp.Close() }()
	if _, err := tmp.ReadFrom(src); err != nil {
		_ = os.Remove(tmp.Name())
		return b, "", stageError{"could not read the backup file", err}
	}
	return b, tmp.Name(), nil
}

// drill restores the backup into a scratch database, compares every table's
// row count with the counts taken with the dump, and checks that each live
// media file it lists can be read.
func (s *Store) drill(ctx context.Context, id, backupID uuid.UUID) error {
	if err := s.stage(ctx, id, "fetching the backup", 10); err != nil {
		return err
	}
	b, path, err := s.fetch(ctx, backupID)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(path) }()
	var want map[string]int64
	if err := s.pool.QueryRow(ctx, `SELECT table_counts FROM backups WHERE id = $1`, backupID).Scan(&want); err != nil {
		return err
	}

	scratch := scratchDatabase(id)
	if err := s.createScratchDatabase(ctx, scratch); err != nil {
		return stageError{"could not create a scratch database; the database user needs the CREATEDB privilege", err}
	}
	defer func() {
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if _, err := s.pool.Exec(dropCtx, `DROP DATABASE IF EXISTS `+pgx.Identifier{scratch}.Sanitize()+` WITH (FORCE)`); err != nil {
			logScratchNotDropped(ctx, scratch, err)
		}
	}()
	if err := s.stage(ctx, id, "restoring into a scratch database", 30); err != nil {
		return err
	}
	if _, err := runTool(ctx, pgEnv(s.pool, scratch), "pg_restore", "--no-password", "--dbname="+scratch,
		"--exit-on-error", "--single-transaction", "--no-owner", "--no-privileges", path); err != nil {
		return stageError{"the backup could not be restored", err}
	}

	if err := s.stage(ctx, id, "comparing tables", 70); err != nil {
		return err
	}
	cc := s.pool.Config().ConnConfig.Copy()
	cc.Database = scratch
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return stageError{"could not open the scratch database", err}
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	got, err := countRows(ctx, conn)
	if err != nil {
		return stageError{"could not count the restored rows", err}
	}
	problems := []Problem{}
	add := func(p Problem) {
		if len(problems) < maxProblems {
			problems = append(problems, p)
		}
	}
	for _, table := range slices.Sorted(maps.Keys(want)) {
		n := want[table]
		restored, ok := got[table]
		switch {
		case !ok:
			add(Problem{Kind: "table", Subject: table, Detail: "missing after the restore"})
		case restored != n:
			add(Problem{Kind: "table", Subject: table, Detail: "backup has " + strconv.FormatInt(n, 10) +
				" rows, the restore has " + strconv.FormatInt(restored, 10)})
		}
	}
	var versions []int64
	if err := conn.QueryRow(ctx, appliedMigrationsSQL).Scan(&versions); err != nil {
		return stageError{"could not read the restored schema version", err}
	}
	if !slices.Equal(versions, b.schemaVersions) {
		add(Problem{Kind: "schema", Subject: "goose_db_version", Detail: "the restored migrations differ from the backup's"})
	}

	if err := s.stage(ctx, id, "reading media files", 85); err != nil {
		return err
	}
	rows, err := conn.Query(ctx, `SELECT storage_key FROM media WHERE status = 'live' ORDER BY storage_key`)
	if err != nil {
		return stageError{"could not list the restored media", err}
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return stageError{"could not list the restored media", err}
	}
	for _, key := range keys {
		err := s.readable(ctx, key)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			add(Problem{Kind: "file", Subject: key, Detail: "could not be read"})
		}
	}
	result := "passed"
	if len(problems) > 0 {
		result = "problems"
	}
	return s.finishRun(ctx, id, result, problems, len(want), len(keys), nil, "")
}

func (s *Store) readable(ctx context.Context, key string) error {
	if sd, ok := s.cfg.Media.(storage.StatDriver); ok {
		_, err := sd.Stat(ctx, key)
		return err
	}
	f, err := s.cfg.Media.Open(ctx, key)
	if err != nil {
		return err
	}
	return f.Close()
}

func writeRestoreList(toc string) (string, error) {
	file, err := os.CreateTemp("", "restore-*.list")
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, err := file.WriteString(restoreList(toc)); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

//go:embed sign_out.sql
var signOutSQL string

//go:embed revoke_tokens.sql
var revokeTokensSQL string

//go:embed keep_accounts.sql
var keepAccountsSQL string

// builtInCapabilities fills the table that keep_accounts.sql compares roles by.
// The names come from the code, never from a request.
func builtInCapabilities() string {
	var rows []string
	for role, held := range auth.RoleCapabilities {
		for capability := range held {
			rows = append(rows, "('"+string(role)+"', '"+string(capability)+"')")
		}
	}
	return "CREATE TEMP TABLE built_in_capabilities (role text, capability text) ON COMMIT DROP;\n" +
		"INSERT INTO pg_temp.built_in_capabilities VALUES " + strings.Join(rows, ", ") + ";\n"
}

// keptAdministrator matches the warning of keep_accounts.sql.
var keptAdministrator = regexp.MustCompile(`kept administrator ([0-9a-f-]{36})`)

// keepValidTokens fills the table revoke_tokens.sql reads. The fence refuses the
// API's writes that end a token, and lockTables, which runs first, holds off the
// sill command's, so none ends after this and before the database is replaced.
const keepValidTokens = `INSERT INTO pg_temp.valid_tokens
	SELECT t.token_hash FROM api_tokens t JOIN users u ON u.id = t.user_id AND u.deactivated_at IS NULL
		WHERE t.expires_at IS NULL OR t.expires_at > now()
	UNION ALL SELECT t.token_hash FROM oauth_access_tokens t JOIN users u ON u.id = t.user_id AND u.deactivated_at IS NULL
		WHERE t.expires_at > now()
	UNION ALL SELECT t.token_hash FROM oauth_refresh_tokens t JOIN users u ON u.id = t.user_id AND u.deactivated_at IS NULL
		WHERE t.expires_at > now() AND t.used_at IS NULL
	UNION ALL SELECT token_hash FROM user_invites WHERE used_at IS NULL AND revoked_at IS NULL
	UNION ALL SELECT p.token_hash FROM preview_links p JOIN users u ON u.id = p.created_by AND u.deactivated_at IS NULL
		WHERE p.revoked_at IS NULL;
`

// holdRun fails unless restore run still keeps writes off, and locks its row.
// Recovery lifts the fence on that row, so it waits for the transaction, and a
// restore that starts replacing the database after recovery cannot.
//
// The rest of the SQL, its COMMIT included, can already be on its way to psql
// when this server dies. The deferred trigger runs at that COMMIT and fails it
// unless the session that held the operations lock still does. Before that it
// revokes the tokens and limits the accounts the backup brought back, because no
// SQL can follow pg_restore's in the same transaction. psql expands no variables
// inside $$, so the trigger reads them from its row, and the dump empties
// search_path before the trigger runs.
const holdRun = `BEGIN;
SELECT 1 / count(*) FROM (SELECT FROM restore_drills WHERE id = :'run' AND fenced FOR UPDATE) held;
CREATE TABLE pg_temp.restore_lock (key bigint, pid int, path text);
CREATE FUNCTION pg_temp.check_restore_lock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM pg_catalog.set_config('search_path', NEW.path, true);
	PERFORM pg_temp.revoke_tokens();
	PERFORM pg_temp.keep_accounts();
	-- A copied database must not publish over the live site before an
	-- administrator turns the connection back on for this server. The new version
	-- refuses a write made against any version shown before the restore.
	UPDATE host_connections SET restored = true, enabled = false, auto_publish = false, version = gen_random_uuid();
	IF NOT EXISTS (SELECT FROM pg_catalog.pg_locks l WHERE l.locktype = 'advisory' AND l.granted AND l.pid = NEW.pid
		AND l.objsubid = 1 AND (l.classid::bigint << 32) | l.objid::bigint = NEW.key) THEN
		RAISE EXCEPTION 'the restore lost its lock on the database';
	END IF;
	RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER check_restore_lock AFTER INSERT ON pg_temp.restore_lock
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION pg_temp.check_restore_lock();
INSERT INTO pg_temp.restore_lock VALUES (:lock_key, :lock_pid, current_setting('search_path'));
`

// restoreLockWait is how long a restore tries to lock the tables it replaces,
// and how long any later wait of it for a lock may take. A variable so that tests
// can shorten it.
var restoreLockWait = time.Minute

// lockTables locks every table that pg_restore replaces before anything else
// touches one. Whoever holds one of the tables can be waiting for another, so a
// try that does not get them all lets go of all of them. Each wait of a try is
// shorter than deadlock_timeout, a second by default, after which PostgreSQL
// would end one of the two. It ends an autovacuum only after that second too, so
// every fifth try waits longer.
//
// lock_timeout limits the wait for one table, so a try can go on for much longer.
// statement_timeout, which has to be set before the statement it limits, ends the
// whole DO. When both run out at once, PostgreSQL can report only lock_timeout,
// so the loop looks at the clock as well.
const lockTables = `SELECT set_config('sill.tables', :'tables', true), set_config('sill.lock_wait', :'lock_wait', true),
	set_config('statement_timeout', :'lock_wait', true);
DO $$
DECLARE
	give_up CONSTANT timestamptz := clock_timestamp() + current_setting('sill.lock_wait')::interval;
	tries int := 0;
	locked boolean := false;
BEGIN
	LOOP
		tries := tries + 1;
		PERFORM set_config('lock_timeout', CASE WHEN tries % 5 = 0 THEN '2s' ELSE '400ms' END, true);
		BEGIN
			EXECUTE 'LOCK TABLE ' || current_setting('sill.tables') || ' IN ACCESS EXCLUSIVE MODE';
			locked := true;
		EXCEPTION WHEN lock_not_available OR deadlock_detected THEN
		END;
		IF clock_timestamp() > give_up THEN
			RAISE query_canceled;
		END IF;
		EXIT WHEN locked;
		PERFORM pg_sleep(0.1);
	END LOOP;
	PERFORM set_config('lock_timeout', current_setting('sill.lock_wait'), true);
EXCEPTION WHEN query_canceled THEN
	-- Somebody ended it before the time was up. The second covers the start of
	-- statement_timeout, which is just before give_up is set.
	IF clock_timestamp() < give_up - interval '1 second' THEN
		RAISE;
	END IF;
	RAISE EXCEPTION 'the tables to replace stayed in use';
END $$;
SET LOCAL statement_timeout TO DEFAULT;
`

// replacedTables names, quoted for SQL, the tables of the database that the
// restore list at listPath has. The names come from the catalog, never from input.
func replacedTables(ctx context.Context, q querier, listPath string) (string, error) {
	list, err := os.ReadFile(listPath)
	if err != nil {
		return "", err
	}
	rows, err := q.Query(ctx, `SELECT schemaname, tablename FROM pg_tables ORDER BY 1, 2`)
	if err != nil {
		return "", err
	}
	names, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Schema, Table string }])
	if err != nil {
		return "", err
	}
	var quoted []string
	for _, n := range names {
		if bytes.Contains(list, []byte(" TABLE "+n.Schema+" "+n.Table+" ")) {
			quoted = append(quoted, pgx.Identifier{n.Schema, n.Table}.Sanitize())
		}
	}
	return strings.Join(quoted, ", "), nil
}

// copyScript copies the SQL that pg_restore writes to w. Its header turns
// lock_timeout off; copyScript puts limit there instead.
func copyScript(w io.Writer, script io.Reader, limit string) error {
	const headerLines = 50
	r := bufio.NewReader(script)
	for range headerLines {
		line, err := r.ReadString('\n')
		found := line == "SET lock_timeout = 0;\n"
		if found {
			line = "SET lock_timeout = '" + limit + "';\n"
		}
		if _, werr := io.WriteString(w, line); werr != nil {
			return werr
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if found {
			break
		}
	}
	_, err := io.Copy(w, r)
	return err
}

// replaceDatabase restores the backup over the site's database in one
// transaction, which only run id may commit, and only while lock is held.
// pg_restore cannot check that in its own transaction, so it writes the SQL and
// psql runs it.
func (s *Store) replaceDatabase(ctx context.Context, lock opsLock, id uuid.UUID, path, listPath string) (err error) {
	session := restoreSession + id.String()
	defer func() {
		if err != nil {
			endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoverTimeout)
			defer cancel()
			err = errors.Join(err, endRestoreSessions(endCtx, s.pool, session))
		}
	}()
	tables, err := replacedTables(ctx, s.pool, listPath)
	if err != nil {
		return err
	}
	lockWait := strconv.FormatInt(restoreLockWait.Milliseconds(), 10) + "ms"
	database := s.pool.Config().ConnConfig.Database
	var dumpErr, sqlErr bytes.Buffer
	sql := exec.CommandContext(ctx, "psql", "--no-psqlrc", "--quiet", "--no-password",
		"--set=ON_ERROR_STOP=1", "--set=VERBOSITY=terse", "--set=run="+id.String(),
		"--set=lock_key="+strconv.FormatInt(opsLockKey, 10), "--set=lock_pid="+strconv.Itoa(int(lock.pid)),
		"--set=tables="+tables, "--set=lock_wait="+lockWait, "--dbname="+database)
	sql.Env = append(pgEnv(s.pool, database), "PGOPTIONS=-c lock_timeout="+lockWait, "PGAPPNAME="+session)
	sql.Stderr = &sqlErr
	in, err := sql.StdinPipe()
	if err != nil {
		return err
	}
	if err := sql.Start(); err != nil {
		return err
	}
	// Without --single-transaction, pg_restore commits after large objects.
	dump := exec.CommandContext(ctx, "pg_restore", "--file=-", "--single-transaction", "--clean", "--if-exists",
		"--no-owner", "--no-privileges", "--use-list="+listPath, path)
	dump.Stderr = &dumpErr
	script, err := dump.StdoutPipe()
	if err == nil {
		_, err = io.WriteString(in, holdRun+lockTables+builtInCapabilities()+keepAccountsSQL+revokeTokensSQL+keepValidTokens)
	}
	if err == nil {
		err = dump.Start()
	}
	if err == nil {
		// pg_restore writes the COMMIT last. If it stops before that, psql's end
		// rolls everything back.
		err = copyScript(in, script, lockWait)
		_ = script.Close() // ends a pg_restore that psql no longer reads
		err = errors.Join(dump.Wait(), err)
	}
	_ = in.Close()
	// psql's error comes first: when it stops, pg_restore only loses its reader.
	if waitErr := sql.Wait(); waitErr != nil {
		return newToolError("psql", waitErr, sqlErr.String())
	}
	if err != nil {
		return newToolError("pg_restore", err, dumpErr.String())
	}
	for _, kept := range keptAdministrator.FindAllStringSubmatch(sqlErr.String(), -1) {
		slog.WarnContext(ctx, "the restore left no administrator who is sure to be able to sign in, so one from just before it keeps the role",
			"event", "backups.administrator_kept", "run_id", id, "user_id", kept[1])
	}
	return nil
}

// stopVisitors turns maintenance mode on for restore run id and stores the
// setting to put back on its row. It returns errLockLost, and changes nothing,
// for a run that recovery has marked failed.
func (s *Store) stopVisitors(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE restore_drills
			SET maintenance_before = coalesce((SELECT maintenance_mode FROM site_settings), false)
			WHERE id = $1 AND status = 'running'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errLockLost
		}
		return s.cfg.Maintenance.SetMaintenanceTx(ctx, tx, true)
	})
}

// restore replaces the site's database with the backup. Writes are fenced
// off and everyone is signed out before the current site is backed up, so
// nothing written after that backup is lost. The database is replaced in one
// transaction; an error does not prove that it rolled back.
//
// A restore that loses its operations lock stops where it is, pg_restore
// included, and leaves the fence to Recover.
func (s *Store) restore(ctx context.Context, lock opsLock, id, backupID uuid.UUID, force bool) (err error) {
	s.restoring.Store(true)
	defer s.restoring.Store(false)
	ctx, stopWatching := lock.watch(ctx)
	defer stopWatching()
	if err := s.stage(ctx, id, "checking the backup", 5); err != nil {
		return err
	}
	b, path, err := s.fetch(ctx, backupID)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(path) }()
	problems, err := s.restoreProblems(ctx, s.pool, b, id, force)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return stageError{"restore refused: " + problems[0], errors.New(problems[0])}
	}
	toc, err := runTool(ctx, os.Environ(), "pg_restore", "--list", path)
	if err != nil {
		return stageError{"the backup file could not be read", err}
	}
	listPath, err := writeRestoreList(toc)
	if err != nil {
		return stageError{"could not prepare the restore", err}
	}
	defer func() { _ = os.Remove(listPath) }()

	if err := s.stage(ctx, id, "turning on maintenance mode", 10); err != nil {
		return err
	}
	defer func() {
		stopWatching()
		err = nameLostLock(ctx, "restore", err)
		liftCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoverTimeout)
		defer cancel()
		uerr := s.liftFence(liftCtx, lock, id)
		if uerr == nil {
			return
		}
		logFenceNotLifted(ctx, id, uerr)
		if err == nil {
			err = stageError{"the backup was restored, but its last steps failed; the server tries them again every minute", uerr}
		}
	}()
	if err := s.stopVisitors(ctx, id); err != nil {
		return stageError{"could not turn on maintenance mode", err}
	}
	if err := s.stage(ctx, id, "stopping writes", 12); err != nil {
		return err
	}
	if err := s.fence(ctx, id); err != nil {
		return err
	}
	if !force {
		problem, err := s.otherServers(ctx, s.pool)
		if err != nil {
			return err
		}
		if problem != "" {
			return stageError{"restore refused: " + problem, errors.New(problem)}
		}
	}
	if err := s.stage(ctx, id, "signing everyone out", 15); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, signOutSQL); err != nil {
		return stageError{"could not sign everyone out", err}
	}

	if err := s.stage(ctx, id, "backing up the current site", 20); err != nil {
		return err
	}
	var preID uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		newID, err := db.NewID()
		if err != nil {
			return err
		}
		// Recovery marks this run failed before the backups, so it waits for
		// this transaction or leaves no running restore to back up for.
		if err := tx.QueryRow(ctx, `INSERT INTO backups (id, kind, created_by, status, started_at, progress)
			SELECT $1, 'pre_restore', created_by, 'running', now(), 10 FROM restore_drills
			WHERE id = $2 AND status = 'running' FOR UPDATE RETURNING id`, newID, id).Scan(&preID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE restore_drills SET pre_restore_backup = $2 WHERE id = $1`, id, preID)
		return err
	})
	if err != nil {
		return err
	}
	if err := s.writeBackup(ctx, preID); err != nil {
		return stageError{"could not back up the current site; nothing was restored", err}
	}

	defer s.acceptReads(ctx, id)
	if err := s.stopReads(ctx, id); err != nil {
		return err
	}
	// The marker keeps the trash purge from deleting restored trash on the
	// backup's clock until FinishRestore below, or the purge itself, resets it.
	if err := content.MarkRestore(ctx, s.pool); err != nil {
		return stageError{"could not prepare the restore; nothing was restored", err}
	}
	if err := s.replaceDatabase(ctx, lock, id, path, listPath); err != nil {
		// The marker stays: a nonzero exit does not prove the restore rolled
		// back (the COMMIT acknowledgment can be lost), and the marker may
		// predate this restore. The next purge resets the clock and clears
		// it, which at worst gives the current trash fresh days.
		return stageError{"the restore failed", err}
	}
	if _, err := content.FinishRestore(ctx, s.pool, true); err != nil {
		// The marker stays, so the next trash purge resets the clock first.
		slog.WarnContext(ctx, "restored trash keeps the backup's clock until the next purge", "event", "backups.restore_trash_reset_failed", "err", err)
	}

	// The deferred liftFence signs everyone out.
	return s.stage(ctx, id, "signing everyone out", 95)
}
