package importer

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// Worker scans one uploaded WXR file. It writes object identities and
// checkpoints as it goes, so a retried job resumes from the checkpoint rather
// than starting over; identities upsert by their stable key, which makes the
// re-parse of a few elements after a checkpoint harmless.
type Worker struct {
	river.WorkerDefaults[RunArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
	// checkpointEvery is how many channel elements are scanned between
	// checkpoint writes. Tests set it to 1 to force a resumable position
	// after the first element.
	checkpointEvery int
}

func NewWorker(pool *pgxpool.Pool, driver storage.Driver) *Worker {
	return &Worker{pool: pool, driver: driver, checkpointEvery: 32}
}

func (w *Worker) Timeout(*river.Job[RunArgs]) time.Duration { return 30 * time.Minute }

// stageError carries the failure reason shown to admins; River keeps the
// cause in the job's errors.
type stageError struct {
	reason string
	err    error
}

func (e stageError) Error() string { return e.reason + ": " + e.err.Error() }
func (e stageError) Unwrap() error { return e.err }

func (w *Worker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	var storageKey, sourceRef, source string
	err := w.pool.QueryRow(ctx, `UPDATE wordpress_import_runs
		SET status = 'running', started_at = coalesce(started_at, now()), error = ''
		WHERE id = $1 AND mode = 'scan' AND status NOT IN ('scanned', 'succeeded')
		RETURNING storage_key, source_ref, source`, job.Args.RunID).Scan(&storageKey, &sourceRef, &source)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	notifyImport(ctx, w.pool, job.Args.RunID, "running")
	state, offset, err := w.loadCheckpoint(ctx, job.Args.RunID)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not load the scan checkpoint", err})
	}
	file, err := w.driver.Open(ctx, storageKey)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not open the uploaded file", err})
	}
	defer func() { _ = file.Close() }()
	var pending []ObjectIdentity
	events := 0
	lastOffset := offset
	progress := func(objects []ObjectIdentity, off int64) error {
		pending = append(pending, objects...)
		lastOffset = off
		events++
		if events < w.checkpointEvery {
			return nil
		}
		if err := w.saveCheckpoint(ctx, job.Args.RunID, sourceRef, state, pending, off); err != nil {
			return err
		}
		pending = pending[:0]
		events = 0
		return nil
	}
	var mappings []PermalinkMapping
	if source == "database" {
		snapshot, decodeErr := decodeDatabaseSnapshot(file)
		if decodeErr != nil {
			return w.fail(ctx, job, stageError{"could not scan the export file", decodeErr})
		}
		if err := scanDatabaseDocument(ctx, snapshot.document, offset, state, progress); err != nil {
			return w.fail(ctx, job, stageError{"could not scan the export file", err})
		}
		if err := w.saveCheckpoint(ctx, job.Args.RunID, sourceRef, state, pending, lastOffset); err != nil {
			return w.fail(ctx, job, stageError{"could not record the scan checkpoint", err})
		}
		mappings, err = permalinkMappingsFromDocument(ctx, snapshot.document, sourceRef)
		if err != nil {
			return w.fail(ctx, job, stageError{"could not scan permalink mappings", err})
		}
	} else {
		if err := scanWXR(ctx, file, offset, state, progress); err != nil {
			return w.fail(ctx, job, stageError{"could not scan the export file", err})
		}
		if err := w.saveCheckpoint(ctx, job.Args.RunID, sourceRef, state, pending, lastOffset); err != nil {
			return w.fail(ctx, job, stageError{"could not record the scan checkpoint", err})
		}
		permalinkFile, err := w.driver.Open(ctx, storageKey)
		if err != nil {
			return w.fail(ctx, job, stageError{"could not open the uploaded file", err})
		}
		mappings, err = scanPermalinkMappings(ctx, permalinkFile, sourceRef)
		closeErr := permalinkFile.Close()
		if err != nil {
			return w.fail(ctx, job, stageError{"could not scan permalink mappings", err})
		}
		if closeErr != nil {
			return w.fail(ctx, job, stageError{"could not scan permalink mappings", closeErr})
		}
	}
	report := state.report()
	report.Permalinks.Objects = mappings
	report.Permalinks.Notices = permalinkNotices(sourceRef)
	report.Permalinks.Kept, report.Permalinks.NeedRedirect = permalinkEntryCounts(mappings)
	if err := w.finishScan(ctx, job.Args.RunID, sourceRef, report, mappings); err != nil {
		return w.fail(ctx, job, stageError{"could not record the scan report", err})
	}
	notifyImport(ctx, w.pool, job.Args.RunID, "scanned")
	return nil
}

// finishScan writes the permalink mappings and the finished report in one
// transaction. A retry after a crash here therefore rewrites the same rows
// instead of leaving a report that disagrees with the import map.
func (w *Worker) finishScan(ctx context.Context, runID uuid.UUID, sourceRef string, report Report, mappings []PermalinkMapping) error {
	_, err := db.InTx(ctx, w.pool, func(tx pgx.Tx) (struct{}, error) {
		for _, mapping := range mappings {
			if mapping.ObjectKind == "" || mapping.ObjectSourceID == "" || mapping.Outcome == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO wordpress_import_map (source_ref, kind, source_id, hash, first_run_id, last_run_id, source_path, destination_path, permalink_outcome, permalink_reason, permalink_scan_run_id)
				VALUES ($1, $2, $3, '', $4, $4, $5, $6, $7, $8, $4)
				ON CONFLICT (source_ref, kind, source_id) DO UPDATE
				SET last_run_id = EXCLUDED.last_run_id, source_path = EXCLUDED.source_path,
					destination_path = EXCLUDED.destination_path, permalink_outcome = EXCLUDED.permalink_outcome,
					permalink_reason = EXCLUDED.permalink_reason, permalink_scan_run_id = EXCLUDED.permalink_scan_run_id,
					updated_at = now()`,
				sourceRef, mapping.ObjectKind, mapping.ObjectSourceID, runID,
				mapping.SourcePath, mapping.DestinationPath, mapping.Outcome, mapping.Reason); err != nil {
				return struct{}{}, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE wordpress_import_runs
			SET status = 'scanned', report = $2, error = '', finished_at = now()
			WHERE id = $1`, runID, report); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	return err
}

func (w *Worker) loadCheckpoint(ctx context.Context, runID uuid.UUID) (*scanState, int64, error) {
	state := &scanState{}
	var offset int64
	err := w.pool.QueryRow(ctx, `SELECT offset_bytes, state FROM wordpress_import_checkpoints WHERE run_id = $1`, runID).
		Scan(&offset, state)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	return state, offset, nil
}

// saveCheckpoint upserts the objects scanned since the last checkpoint and
// the checkpoint itself in one transaction. The offset guard keeps a stale
// concurrent writer from moving the checkpoint backwards.
func (w *Worker) saveCheckpoint(ctx context.Context, runID uuid.UUID, sourceRef string,
	state *scanState, objects []ObjectIdentity, offset int64) error {
	_, err := db.InTx(ctx, w.pool, func(tx pgx.Tx) (struct{}, error) {
		for _, obj := range objects {
			if _, err := tx.Exec(ctx, `INSERT INTO wordpress_import_map (source_ref, kind, source_id, hash, first_run_id, last_run_id)
				VALUES ($1, $2, $3, $4, $5, $5)
				ON CONFLICT (source_ref, kind, source_id) DO UPDATE
				SET last_run_id = EXCLUDED.last_run_id, hash = EXCLUDED.hash, updated_at = now()`,
				sourceRef, obj.Kind, obj.SourceID, obj.Hash, runID); err != nil {
				return struct{}{}, err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO wordpress_import_checkpoints (run_id, phase, offset_bytes, elements_done, state)
			VALUES ($1, 'scan', $2, $3, $4)
			ON CONFLICT (run_id) DO UPDATE
			SET phase = EXCLUDED.phase, offset_bytes = EXCLUDED.offset_bytes,
				elements_done = EXCLUDED.elements_done, state = EXCLUDED.state, updated_at = now()
			WHERE wordpress_import_checkpoints.offset_bytes <= EXCLUDED.offset_bytes`,
			runID, offset, state.Elements, state); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	return err
}

// fail records the safe reason and returns err so River retries; a successful
// retry rewrites the row to running.
func (w *Worker) fail(ctx context.Context, job *river.Job[RunArgs], err error) error {
	reason := "scan failed"
	var stage stageError
	if errors.As(err, &stage) {
		reason = stage.reason
	}
	if _, dbErr := w.pool.Exec(ctx, `UPDATE wordpress_import_runs
		SET status = 'failed', error = $2, finished_at = now()
		WHERE id = $1`, job.Args.RunID, reason); dbErr != nil {
		return errors.Join(err, dbErr)
	}
	notifyImport(context.WithoutCancel(ctx), w.pool, job.Args.RunID, "failed")
	return err
}

func notifyImport(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, status string) {
	// Live UI hint; River must not retry a committed import transition on a notify error.
	_ = adminevents.Publish(ctx, pool, adminevents.Event{
		Type:   adminevents.TypeJobChanged,
		Kind:   adminevents.JobImport,
		JobID:  id.String(),
		Status: status,
	})
}
