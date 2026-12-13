package backups

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// MaintenanceArgs is the hourly job that starts scheduled backups, deletes
// expired backup files and closes runs whose job was lost.
type MaintenanceArgs struct{}

func (MaintenanceArgs) Kind() string { return "backup_maintenance" }

func (MaintenanceArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 3}
}

func MaintenancePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return MaintenanceArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

type MaintenanceWorker struct {
	river.WorkerDefaults[MaintenanceArgs]
	store *Store
}

func NewMaintenanceWorker(s *Store) *MaintenanceWorker { return &MaintenanceWorker{store: s} }

func (w *MaintenanceWorker) Work(ctx context.Context, _ *river.Job[MaintenanceArgs]) error {
	s := w.store
	if err := s.Recover(ctx); err != nil {
		return err
	}
	if err := s.closeAbandoned(ctx); err != nil {
		return err
	}
	if err := s.scheduleDue(ctx); err != nil {
		return err
	}
	return s.deleteExpired(ctx)
}

// closeAbandoned fails runs that never started: their job was lost.
func (s *Store) closeAbandoned(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `UPDATE backups
		SET status = 'failed', error = 'the backup never started', finished_at = now()
		WHERE status = 'queued' AND created_at < now() - make_interval(secs => $1)`, abandonedAfter.Seconds()); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE restore_drills
		SET status = 'failed', result = 'failed', error = 'the job never started', finished_at = now()
		WHERE status = 'queued' AND created_at < now() - make_interval(secs => $1)`, abandonedAfter.Seconds())
	return err
}

// scheduleDue queues a scheduled backup when no backup started within the
// interval. River runs periodic jobs on the leader only, so two servers do
// not both queue one.
func (s *Store) scheduleDue(ctx context.Context) error {
	if s.cfg.Interval <= 0 || ToolsProblem(ctx, s.pool) != "" {
		return nil
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backups WHERE kind <> 'pre_restore' AND status <> 'failed'
			AND created_at > now() - make_interval(secs => $1))`, s.cfg.Interval.Seconds()).Scan(&recent); err != nil {
			return err
		}
		if recent {
			return nil
		}
		_, err := s.queueBackup(ctx, tx, "scheduled", uuid.Nil)
		return err
	})
	if db.IsUniqueViolation(err) {
		return nil // a manual backup was queued meanwhile
	}
	return err
}

// deleteExpired deletes the files of expired backups; the rows stay as history.
func (s *Store) deleteExpired(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id, file_key FROM backups
		WHERE file_key <> '' AND expires_at <= now() ORDER BY expires_at LIMIT 100`)
	if err != nil {
		return err
	}
	type expired struct {
		ID  uuid.UUID
		Key string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[expired])
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range list {
		if err := s.driver.Delete(ctx, b.Key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		if _, err := s.pool.Exec(ctx, `UPDATE backups SET file_key = '' WHERE id = $1`, b.ID); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
