package importer

import (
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

const cols = `id, mode, source, source_ref, filename, size_bytes, sha256, status, report, error,
	created_by, created_at, started_at, finished_at, storage_key`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var report json.RawMessage
	var checkpointPhase *string
	var checkpointOffset *int64
	var checkpointElements *int
	var checkpointUpdated *time.Time
	err := row.Scan(&r.ID, &r.Mode, &r.Source, &r.SourceRef, &r.Filename, &r.SizeBytes, &r.SHA256,
		&r.Status, &report, &r.Error, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.storageKey,
		&checkpointPhase, &checkpointOffset, &checkpointElements, &checkpointUpdated)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if len(report) > 2 {
		var rep Report
		if err := json.Unmarshal(report, &rep); err == nil {
			r.Report = &rep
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

// Retry requeues the scan of one unfinished run. It never creates a second
// run: the same run row keeps its checkpoint, and the River job is unique by
// run ID, so a retry while a job is still active is a no-op.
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
		if mode != "scan" {
			return Run{}, ErrNotScanRun
		}
		if status == "scanned" || status == "succeeded" {
			return Run{}, ErrComplete
		}
		r, err := scanRun(tx.QueryRow(ctx, `UPDATE wordpress_import_runs
			SET status = 'queued', error = '', finished_at = NULL
			WHERE id = $1
			RETURNING `+cols+`, NULL, NULL, NULL, NULL`, id))
		if err != nil {
			return Run{}, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, RunArgs{RunID: id}, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
}
