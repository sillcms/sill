// Package backups takes database backups, checks them with restore drills and
// restores them over the live site, each as a River job. Backup files are
// written through a storage driver that must not be served publicly: only the
// admin download route reads them.
package backups

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

const (
	Queue = "backups"
	// maxProblems caps the drill problems kept on one run.
	maxProblems = 100
	// abandonedAfter is longer than any job timeout, so a run still open after
	// it lost its job to a crash or a deploy.
	abandonedAfter = 6 * time.Hour
)

var (
	ErrNotFound       = db.NotFound("not found")
	ErrNotReady       = db.Conflict("backup is not ready to download")
	ErrBusy           = db.Conflict("this backup is in use by a running backup, drill or restore")
	ErrRestoreRunning = db.Conflict("a restore is already queued or running")
	ErrBackupRunning  = db.Conflict("a backup is already queued or running")
	ErrExpired        = errors.New("backup file has expired")
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Backup struct {
	ID            uuid.UUID  `json:"id"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	Progress      int        `json:"progress"`
	SizeBytes     int64      `json:"size_bytes"`
	SchemaVersion int64      `json:"schema_version"`
	Error         string     `json:"error"`
	CreatedBy     *uuid.UUID `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	ExpiresAt     *time.Time `json:"expires_at"`
	Downloadable  bool       `json:"downloadable"`
	fileKey       string
	// schemaVersions is every migration applied when the backup was taken.
	schemaVersions []int64
}

// Run is a restore drill or a restore.
type Run struct {
	ID                 uuid.UUID  `json:"id"`
	Kind               string     `json:"kind"`
	BackupID           *uuid.UUID `json:"backup_id"`
	PreRestoreBackupID *uuid.UUID `json:"pre_restore_backup_id"`
	Status             string     `json:"status"`
	Result             string     `json:"result"`
	Stage              string     `json:"stage"`
	Progress           int        `json:"progress"`
	TablesChecked      int        `json:"tables_checked"`
	FilesChecked       int        `json:"files_checked"`
	Problems           []Problem  `json:"problems"`
	Error              string     `json:"error"`
	CreatedBy          *uuid.UUID `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
	StartedAt          *time.Time `json:"started_at"`
	FinishedAt         *time.Time `json:"finished_at"`
}

// Problem is one thing a drill found wrong: a table whose rows differ from
// the backup, or a media file that could not be read.
type Problem struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Detail  string `json:"detail"`
}

type Status struct {
	// Problem says why backups cannot run on this server, or is "".
	Problem         string     `json:"problem"`
	LastBackup      *Backup    `json:"last_backup"`
	NextRunAt       *time.Time `json:"next_run_at"`
	IntervalSeconds int64      `json:"interval_seconds"`
	RetentionDays   int        `json:"retention_days"`
	Storage         Storage    `json:"storage"`
	LastDrill       *Run       `json:"last_drill"`
	// Restore is the queued or running restore, if there is one.
	Restore *Run `json:"restore"`
}

type Storage struct {
	UsedBytes int64 `json:"used_bytes"`
	Files     int   `json:"files"`
	// FreeBytes is nil when the free space of the backup storage is unknown.
	FreeBytes *int64 `json:"free_bytes"`
}

// Preview is what a restore of one backup would do, and whether it may run.
type Preview struct {
	Backup        Backup   `json:"backup"`
	CanRestore    bool     `json:"can_restore"`
	Problems      []string `json:"problems"`
	ConfirmPhrase string   `json:"confirm_phrase"`
	Impact        Impact   `json:"impact"`
	LastDrill     *Run     `json:"last_drill"`
	Steps         []string `json:"steps"`
}

// Impact counts what changed after the backup was taken; a restore undoes it.
type Impact struct {
	Since            time.Time `json:"since"`
	EntriesCreated   int       `json:"entries_created"`
	EntriesUpdated   int       `json:"entries_updated"`
	EntriesPublished int       `json:"entries_published"`
	MediaUploaded    int       `json:"media_uploaded"`
}

var restoreSteps = []string{
	"turn on maintenance mode",
	"sign everyone out",
	"back up the current site",
	"restore the backup in one transaction; passwords and other ways to sign in stay as they are, and accounts, roles, API tokens, app grants, invitations and share links that have ended since stay ended",
	"sign everyone out again and restore the maintenance setting",
}

type MaintenanceSwitch interface {
	SetMaintenanceTx(ctx context.Context, tx pgx.Tx, on bool) error
}

type jobClient interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
	QueuePauseTx(ctx context.Context, tx pgx.Tx, name string, opts *river.QueuePauseOpts) error
	QueueResumeTx(ctx context.Context, tx pgx.Tx, name string, opts *river.QueuePauseOpts) error
}

type Config struct {
	// Dir is the local directory behind the backup storage driver.
	Dir string
	// Interval between scheduled backups; 0 turns them off.
	Interval  time.Duration
	Retention time.Duration
	// Media is checked by drills: every live media file must be readable.
	Media       storage.Driver
	Maintenance MaintenanceSwitch
}

type Store struct {
	pool   *pgxpool.Pool
	jobs   jobClient
	driver storage.Driver
	cfg    Config
	// gate is held for reading by every API write on this server and taken
	// for writing by a restore once its fence is up; see AdmitWrite.
	gate sync.RWMutex
	// restoring is set while this server runs a restore, also after the restore
	// lost its operations lock and is still stopping.
	restoring atomic.Bool
	// readsStopped is set while a restore, on this server or another one,
	// replaces the database; see stopReads.
	readsStopped atomic.Bool
	// readsMu keeps a look for a restore and the change of readsStopped that
	// follows from it together, so an older look can't undo a newer one.
	readsMu sync.Mutex
	// instance is this server's row in server_heartbeats; see Heartbeat.
	instance uuid.UUID
}

func NewStore(pool *pgxpool.Pool, jobs jobClient, driver storage.Driver, cfg Config) *Store {
	return &Store{pool: pool, jobs: jobs, driver: driver, cfg: cfg, instance: uuid.Must(uuid.NewV7())}
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// appliedMigrationsSQL lists every applied migration in order. Comparing the
// whole set, not the newest, matters because lower-numbered migrations from
// parallel branches can be applied after higher ones.
const appliedMigrationsSQL = `SELECT coalesce(array_agg(DISTINCT version_id ORDER BY version_id), '{}')
	FROM goose_db_version WHERE is_applied`

const backupCols = `id, kind, status, progress, size_bytes, schema_version, error, created_by,
	created_at, started_at, finished_at, expires_at,
	(status = 'succeeded' AND file_key <> '' AND expires_at > now()), file_key, schema_versions`

func scanBackup(row pgx.Row) (Backup, error) {
	var b Backup
	err := row.Scan(&b.ID, &b.Kind, &b.Status, &b.Progress, &b.SizeBytes, &b.SchemaVersion, &b.Error, &b.CreatedBy,
		&b.CreatedAt, &b.StartedAt, &b.FinishedAt, &b.ExpiresAt, &b.Downloadable, &b.fileKey, &b.schemaVersions)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

const runCols = `id, kind, backup_id, pre_restore_backup, status, result, stage, progress, tables_checked,
	files_checked, problems, error, created_by, created_at, started_at, finished_at`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Kind, &r.BackupID, &r.PreRestoreBackupID, &r.Status, &r.Result, &r.Stage, &r.Progress,
		&r.TablesChecked, &r.FilesChecked, &r.Problems, &r.Error, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func optionalRun(row pgx.Row) (*Run, error) {
	r, err := scanRun(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func nilIfZero(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// List returns backups newest first; limit is clamped to 1..100 (default 50).
func (s *Store) List(ctx context.Context, limit, offset int) ([]Backup, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+backupCols+` FROM backups ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`,
		min(limit, 100), max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Backup, error) {
	return scanBackup(s.pool.QueryRow(ctx, `SELECT `+backupCols+` FROM backups WHERE id = $1`, id))
}

// ListRuns returns drills and restores newest first; kind "" lists both.
func (s *Store) ListRuns(ctx context.Context, kind string, limit, offset int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM restore_drills WHERE ($1::text = '' OR kind = $1)
		ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3`, kind, min(limit, 100), max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRun(ctx context.Context, id uuid.UUID) (Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM restore_drills WHERE id = $1`, id))
}

// Create queues a manual backup.
func (s *Store) Create(ctx context.Context, userID uuid.UUID) (Backup, error) {
	if problem := ToolsProblem(ctx, s.pool); problem != "" {
		return Backup{}, db.Conflict("backups cannot run: " + problem)
	}
	b, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Backup, error) {
		return s.queueBackup(ctx, tx, "manual", userID)
	})
	if db.IsUniqueViolation(err) {
		return Backup{}, ErrBackupRunning
	}
	return b, err
}

func (s *Store) queueBackup(ctx context.Context, tx pgx.Tx, kind string, userID uuid.UUID) (Backup, error) {
	id, err := db.NewID()
	if err != nil {
		return Backup{}, err
	}
	b, err := scanBackup(tx.QueryRow(ctx, `INSERT INTO backups (id, kind, created_by) VALUES ($1, $2, $3) RETURNING `+backupCols,
		id, kind, nilIfZero(userID)))
	if err != nil {
		return Backup{}, err
	}
	if _, err := s.jobs.InsertTx(ctx, tx, BackupArgs{BackupID: b.ID}, nil); err != nil {
		return Backup{}, err
	}
	return b, nil
}

// Delete removes a finished backup and its file. A backup in use by a
// queued or running backup, drill or restore cannot be deleted.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return err
		}
		var status, key string
		err := tx.QueryRow(ctx, `SELECT status, file_key FROM backups WHERE id = $1 FOR UPDATE`, id).Scan(&status, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var inUse bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills
			WHERE (backup_id = $1 OR pre_restore_backup = $1) AND status IN ('queued', 'running'))`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse || status == "queued" || status == "running" {
			return ErrBusy
		}
		if _, err := tx.Exec(ctx, `DELETE FROM backups WHERE id = $1`, id); err != nil {
			return err
		}
		// Inside the transaction, so a file that cannot be deleted keeps its row.
		if key != "" {
			if err := s.driver.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
		}
		return nil
	})
}

// Open returns a downloadable backup's file. The caller closes the reader.
func (s *Store) Open(ctx context.Context, id uuid.UUID) (Backup, io.ReadCloser, error) {
	b, err := s.Get(ctx, id)
	if err != nil {
		return b, nil, err
	}
	if b.Status != "succeeded" {
		return b, nil, ErrNotReady
	}
	if !b.Downloadable {
		return b, nil, ErrExpired
	}
	f, err := s.driver.Open(ctx, b.fileKey)
	if errors.Is(err, storage.ErrNotFound) {
		return b, nil, ErrExpired
	}
	return b, f, err
}

// Status summarizes backups for the admin overview.
func (s *Store) Status(ctx context.Context) (Status, error) {
	st := Status{
		Problem:         ToolsProblem(ctx, s.pool),
		IntervalSeconds: int64(s.cfg.Interval / time.Second),
		RetentionDays:   int(s.cfg.Retention / (24 * time.Hour)),
	}
	last, err := scanBackup(s.pool.QueryRow(ctx, `SELECT `+backupCols+` FROM backups
		WHERE status = 'succeeded' ORDER BY finished_at DESC, id DESC LIMIT 1`))
	switch {
	case err == nil:
		st.LastBackup = &last
	case !errors.Is(err, ErrNotFound):
		return Status{}, err
	}
	if s.cfg.Interval > 0 {
		var latest *time.Time
		if err := s.pool.QueryRow(ctx, `SELECT max(created_at) FROM backups
			WHERE kind <> 'pre_restore' AND status <> 'failed'`).Scan(&latest); err != nil {
			return Status{}, err
		}
		next := time.Now()
		if latest != nil && latest.Add(s.cfg.Interval).After(next) {
			next = latest.Add(s.cfg.Interval)
		}
		st.NextRunAt = &next
	}
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(sum(size_bytes), 0), count(*) FROM backups WHERE file_key <> ''`).
		Scan(&st.Storage.UsedBytes, &st.Storage.Files); err != nil {
		return Status{}, err
	}
	st.Storage.FreeBytes = freeBytes(s.cfg.Dir)
	if st.LastDrill, err = optionalRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM restore_drills
		WHERE kind = 'drill' ORDER BY created_at DESC, id DESC LIMIT 1`)); err != nil {
		return Status{}, err
	}
	if st.Restore, err = optionalRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM restore_drills
		WHERE kind = 'restore' AND status IN ('queued', 'running') LIMIT 1`)); err != nil {
		return Status{}, err
	}
	return st, nil
}

// ConfirmPhrase is what an admin types to restore b.
func ConfirmPhrase(b Backup) string {
	return "RESTORE " + b.CreatedAt.UTC().Format("2006-01-02 15:04")
}

// Preview checks whether b can be restored and counts what a restore would
// undo. It changes nothing.
func (s *Store) Preview(ctx context.Context, id uuid.UUID) (Preview, error) {
	b, err := s.Get(ctx, id)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Backup: b, ConfirmPhrase: ConfirmPhrase(b), Steps: restoreSteps}
	if p.Problems, err = s.restoreProblems(ctx, s.pool, b, uuid.Nil, false); err != nil {
		return Preview{}, err
	}
	p.CanRestore = len(p.Problems) == 0
	if b.StartedAt != nil {
		p.Impact.Since = *b.StartedAt
		// Spans every language: the restore replaces the whole site.
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > $1),
				count(*) FILTER (WHERE created_at <= $1 AND updated_at > $1),
				count(*) FILTER (WHERE status = 'published' AND published_at > $1),
				(SELECT count(*) FROM media WHERE created_at > $1)
			FROM entries`, *b.StartedAt).Scan(&p.Impact.EntriesCreated, &p.Impact.EntriesUpdated,
			&p.Impact.EntriesPublished, &p.Impact.MediaUploaded); err != nil {
			return Preview{}, err
		}
	}
	if p.LastDrill, err = optionalRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM restore_drills
		WHERE kind = 'drill' AND backup_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, id)); err != nil {
		return Preview{}, err
	}
	return p, nil
}

// restoreProblems lists why b cannot be restored now. self is the restore
// asking, which does not count as another restore in progress. force leaves
// out other running API servers.
func (s *Store) restoreProblems(ctx context.Context, q querier, b Backup, self uuid.UUID, force bool) ([]string, error) {
	problems := []string{}
	if problem := ToolsProblem(ctx, s.pool); problem != "" {
		problems = append(problems, problem)
	}
	if b.Status != "succeeded" {
		problems = append(problems, "the backup did not finish")
	} else if !b.Downloadable {
		problems = append(problems, "the backup file has expired")
	}
	var current []int64
	if err := q.QueryRow(ctx, appliedMigrationsSQL).Scan(&current); err != nil {
		return nil, err
	}
	if b.Status == "succeeded" && !slices.Equal(b.schemaVersions, current) {
		problems = append(problems, "the backup was taken on a different database schema: its applied migrations differ from the site's")
	}
	var running bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE kind = 'restore'
		AND status IN ('queued', 'running') AND id <> $1)`, self).Scan(&running); err != nil {
		return nil, err
	}
	if running {
		problems = append(problems, "another restore is queued or running")
	}
	if !force {
		others, err := s.otherServers(ctx, q)
		if err != nil {
			return nil, err
		}
		if others != "" {
			problems = append(problems, others)
		}
	}
	return problems, nil
}

// Restore queues a restore of backup id over the live site. confirm must be
// the backup's ConfirmPhrase, and the preview must show no problems; force
// lets it run while other API servers are up.
func (s *Store) Restore(ctx context.Context, userID, id uuid.UUID, confirm string, force bool) (Run, error) {
	b, err := s.Get(ctx, id)
	if err != nil {
		return Run{}, err
	}
	if confirm != ConfirmPhrase(b) {
		return Run{}, ValidationError{Msg: "type " + ConfirmPhrase(b) + " to confirm the restore", Field: "confirm"}
	}
	r, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		problems, err := s.restoreProblems(ctx, tx, b, uuid.Nil, force)
		if err != nil {
			return Run{}, err
		}
		if len(problems) > 0 {
			return Run{}, db.Conflict("restore refused: " + problems[0])
		}
		return s.queueRun(ctx, tx, "restore", b.ID, userID, force)
	})
	if db.IsUniqueViolation(err) {
		return Run{}, ErrRestoreRunning
	}
	return r, err
}

// Drill queues a restore drill of backup id, or of the newest downloadable
// backup when id is nil.
func (s *Store) Drill(ctx context.Context, userID uuid.UUID, id *uuid.UUID) (Run, error) {
	if problem := ToolsProblem(ctx, s.pool); problem != "" {
		return Run{}, db.Conflict("drills cannot run: " + problem)
	}
	var b Backup
	var err error
	if id != nil {
		b, err = s.Get(ctx, *id)
	} else {
		b, err = scanBackup(s.pool.QueryRow(ctx, `SELECT `+backupCols+` FROM backups
			WHERE status = 'succeeded' AND file_key <> '' AND expires_at > now() ORDER BY created_at DESC, id DESC LIMIT 1`))
		if errors.Is(err, ErrNotFound) {
			return Run{}, ValidationError{Msg: "there is no backup to drill: back up first"}
		}
	}
	if err != nil {
		return Run{}, err
	}
	if !b.Downloadable {
		return Run{}, ValidationError{Msg: "this backup did not finish or its file has expired", Field: "backup_id"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		return s.queueRun(ctx, tx, "drill", b.ID, userID, false)
	})
}

func (s *Store) queueRun(ctx context.Context, tx pgx.Tx, kind string, backupID, userID uuid.UUID, force bool) (Run, error) {
	id, err := db.NewID()
	if err != nil {
		return Run{}, err
	}
	r, err := scanRun(tx.QueryRow(ctx, `INSERT INTO restore_drills (id, kind, backup_id, created_by)
		VALUES ($1, $2, $3, $4) RETURNING `+runCols, id, kind, backupID, nilIfZero(userID)))
	if err != nil {
		return Run{}, err
	}
	if _, err := s.jobs.InsertTx(ctx, tx, RunArgs{RunID: r.ID, Force: force}, nil); err != nil {
		return Run{}, err
	}
	return r, nil
}
