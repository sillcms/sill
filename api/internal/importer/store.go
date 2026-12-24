package importer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

type Store struct {
	pool   *pgxpool.Pool
	jobs   jobInserter
	driver storage.Driver
}

func NewStore(pool *pgxpool.Pool, jobs jobInserter, driver storage.Driver) *Store {
	return &Store{pool: pool, jobs: jobs, driver: driver}
}

const cols = `id, mode, scan_run_id, source, source_ref, filename, size_bytes, sha256, status, report, error,
	created_by, created_at, started_at, finished_at, storage_key`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var report json.RawMessage
	var checkpointPhase *string
	var checkpointOffset *int64
	var checkpointElements *int
	var checkpointUpdated *time.Time
	err := row.Scan(&r.ID, &r.Mode, &r.ScanRunID, &r.Source, &r.SourceRef, &r.Filename, &r.SizeBytes, &r.SHA256,
		&r.Status, &report, &r.Error, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.storageKey,
		&checkpointPhase, &checkpointOffset, &checkpointElements, &checkpointUpdated)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if len(report) > 2 {
		switch r.Mode {
		case "import":
			var rep ImportReport
			if err := json.Unmarshal(report, &rep); err == nil {
				// Reports written before permalinks were imported lack these.
				if rep.PermalinkConflicts == nil {
					rep.PermalinkConflicts = []PermalinkConflict{}
				}
				if rep.PermalinkNotices == nil {
					rep.PermalinkNotices = []string{}
				}
				r.ImportReport = &rep
			}
		default:
			var rep Report
			if err := json.Unmarshal(report, &rep); err == nil {
				if rep.Permalinks.Objects == nil {
					rep.Permalinks.Objects = []PermalinkMapping{}
				}
				if rep.Permalinks.Notices == nil {
					rep.Permalinks.Notices = []string{}
				}
				r.Report = &rep
			}
		}
	}
	if checkpointPhase != nil {
		r.Checkpoint = &Checkpoint{
			Phase:        *checkpointPhase,
			OffsetBytes:  *checkpointOffset,
			ElementsDone: *checkpointElements,
			UpdatedAt:    *checkpointUpdated,
		}
	}
	return r, nil
}

const getSQL = `SELECT ` + cols + `, c.phase, c.offset_bytes, c.elements_done, c.updated_at
	FROM wordpress_import_runs r
	LEFT JOIN wordpress_import_checkpoints c ON c.run_id = r.id
	WHERE r.id = $1`

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Run, error) {
	return scanRun(s.pool.QueryRow(ctx, getSQL, id))
}

// cleanFilename keeps only the final path segment and drops control
// characters, so the stored name is safe to show back to admins.
func cleanFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if len(name) > 200 {
		name = name[len(name)-200:]
	}
	if name == "" || name == "." || name == "/" {
		return "export.xml"
	}
	return name
}

// CreateWXRScan validates the upload while streaming it into a temporary
// file, stores it under the run's own key, and records the queued run and its
// scan job in one transaction. Nothing else is written: the scan itself makes
// no entries, users, terms, media, menus or redirects.
func (s *Store) CreateWXRScan(ctx context.Context, userID uuid.UUID, filename string, r io.Reader, maxBytes int64) (Run, error) {
	if maxBytes <= 0 {
		maxBytes = MaxWXRBytes
	}
	tmp, err := os.CreateTemp("", "wxr-upload-*")
	if err != nil {
		return Run{}, err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	hash := sha256.New()
	info, err := ValidateWXR(io.TeeReader(r, io.MultiWriter(tmp, hash)), maxBytes)
	if err != nil {
		return Run{}, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return Run{}, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return Run{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return Run{}, err
	}
	key := KeyPrefix + "/" + id.String() + ".xml"
	if err := s.driver.Put(ctx, key, tmp, size, "application/xml"); err != nil {
		return Run{}, err
	}
	sha := hex.EncodeToString(hash.Sum(nil))
	sourceRef := sourceRefFor(info, sha)
	var createdBy *uuid.UUID
	if userID != uuid.Nil {
		createdBy = &userID
	}
	run, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		r, err := scanRun(tx.QueryRow(ctx, `INSERT INTO wordpress_import_runs
			(id, mode, source, source_ref, filename, storage_key, sha256, size_bytes, created_by)
			VALUES ($1, 'scan', 'wxr', $2, $3, $4, $5, $6, $7)
			RETURNING `+cols+`, NULL, NULL, NULL, NULL`,
			id, sourceRef, cleanFilename(filename), key, sha, size, createdBy))
		if err != nil {
			return Run{}, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, RunArgs{RunID: id}, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
	if err != nil {
		// The stored file has no owner now; a failure later in the scan is
		// fine because the key is stable, but a failed create must not leak it.
		_ = s.driver.Delete(ctx, key)
		return Run{}, err
	}
	return run, nil
}

// CreateDatabaseScan stores one database snapshot as the scan run's
// artifact. The snapshot was read by the CLI inside one read-only transaction;
// from here on the scan and import pipeline is the same one a WXR upload uses.
// The database address and password never enter the artifact, the run row or
// the object storage key.
func (s *Store) CreateDatabaseScan(ctx context.Context, userID uuid.UUID, snapshot DatabaseSnapshot) (Run, error) {
	data, err := encodeDatabaseSnapshot(snapshot)
	if err != nil {
		return Run{}, err
	}
	if int64(len(data)) > MaxWXRBytes {
		return Run{}, errWordPressDatabaseSize
	}
	id, err := db.NewID()
	if err != nil {
		return Run{}, err
	}
	key := KeyPrefix + "/" + id.String() + ".json"
	if err := s.driver.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/json"); err != nil {
		return Run{}, err
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	sourceRef := canonicalSiteURL(snapshot.SiteURL)
	if sourceRef == "" {
		sourceRef = "database-sha256:" + sha
	}
	var createdBy *uuid.UUID
	if userID != uuid.Nil {
		createdBy = &userID
	}
	run, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		r, err := scanRun(tx.QueryRow(ctx, `INSERT INTO wordpress_import_runs
			(id, mode, source, source_ref, filename, storage_key, sha256, size_bytes, created_by)
			VALUES ($1, 'scan', 'database', $2, $3, $4, $5, $6, $7)
			RETURNING `+cols+`, NULL, NULL, NULL, NULL`,
			id, sourceRef, "wordpress-database.json", key, sha, int64(len(data)), createdBy))
		if err != nil {
			return Run{}, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, RunArgs{RunID: id}, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
	if err != nil {
		// Same orphaned-object rule as the WXR upload path.
		_ = s.driver.Delete(ctx, key)
		return Run{}, err
	}
	return run, nil
}

// importForScan returns the import run started from scan, or ErrNotFound.
func (s *Store) importForScan(ctx context.Context, scanID uuid.UUID) (Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+cols+`, c.phase, c.offset_bytes, c.elements_done, c.updated_at
		FROM wordpress_import_runs r
		LEFT JOIN wordpress_import_checkpoints c ON c.run_id = r.id
		WHERE r.scan_run_id = $1`, scanID))
}

// StartImport copies the scan's stored export to its own import run and queues
// the execution job in the same transaction that creates the run. Starting a
// scan that already has an import returns that import run, so the endpoint
// cannot start two copies of the same objects.
func (s *Store) StartImport(ctx context.Context, userID, scanID uuid.UUID, createAccounts bool) (Run, error) {
	scan, err := s.Get(ctx, scanID)
	if err != nil {
		return Run{}, err
	}
	if scan.Mode != "scan" || scan.Status != "scanned" {
		return Run{}, ErrNotScanned
	}
	existing, err := s.importForScan(ctx, scanID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Run{}, err
	}
	source, err := s.driver.Open(ctx, scan.storageKey)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = source.Close() }()
	id, err := db.NewID()
	if err != nil {
		return Run{}, err
	}
	ext, mime := ".xml", "application/xml"
	if scan.Source == "database" {
		ext, mime = ".json", "application/json"
	}
	key := KeyPrefix + "/" + id.String() + ext
	if err := s.driver.Put(ctx, key, source, scan.SizeBytes, mime); err != nil {
		return Run{}, err
	}
	var createdBy *uuid.UUID
	if userID != uuid.Nil {
		createdBy = &userID
	}
	run, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		r, err := scanRun(tx.QueryRow(ctx, `INSERT INTO wordpress_import_runs
			(id, mode, scan_run_id, source, source_ref, filename, storage_key, sha256, size_bytes, created_by, create_accounts)
			VALUES ($1, 'import', $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING `+cols+`, NULL, NULL, NULL, NULL`,
			id, scanID, scan.Source, scan.SourceRef, scan.Filename, key, scan.SHA256, scan.SizeBytes, createdBy, createAccounts))
		if err != nil {
			return Run{}, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, ExecuteArgs{RunID: id}, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
	if err != nil {
		_ = s.driver.Delete(ctx, key)
		if db.IsUniqueViolation(err) {
			if existing, lookupErr := s.importForScan(ctx, scanID); lookupErr == nil {
				return existing, nil
			}
		}
		return Run{}, err
	}
	return run, nil
}

// Retry requeues one unfinished run. It never creates a second run: the same
// run row keeps its checkpoint, and the River job is unique by run ID, so a
// retry while a job is still active is a no-op.
func (s *Store) Retry(ctx context.Context, id uuid.UUID) (Run, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		var mode, status string
		err := tx.QueryRow(ctx, `SELECT mode, status FROM wordpress_import_runs WHERE id = $1 FOR UPDATE`, id).
			Scan(&mode, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return Run{}, ErrNotFound
		}
		if err != nil {
			return Run{}, err
		}
		if (mode == "scan" && status == "scanned") || status == "succeeded" {
			return Run{}, ErrComplete
		}
		r, err := scanRun(tx.QueryRow(ctx, `UPDATE wordpress_import_runs
			SET status = 'queued', error = '', finished_at = NULL
			WHERE id = $1
			RETURNING `+cols+`, NULL, NULL, NULL, NULL`, id))
		if err != nil {
			return Run{}, err
		}
		var args river.JobArgs = RunArgs{RunID: id}
		if mode == "import" {
			args = ExecuteArgs{RunID: id}
		}
		if _, err := s.jobs.InsertTx(ctx, tx, args, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
}
