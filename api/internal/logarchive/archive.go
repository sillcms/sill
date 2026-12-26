// Package logarchive moves expired log rows into Parquet files before deleting them.
package logarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

const (
	batchSize       = 500
	maxDaysPerRun   = 8
	advisoryLockKey = int64(731758751884371)
)

// Retention is how long each table's rows stay only in PostgreSQL.
type Retention struct {
	AuditLog       time.Duration
	LoginHistory   time.Duration
	RedirectHits   time.Duration
	NotFoundEvents time.Duration
}

type Store struct {
	pool       *pgxpool.Pool
	dir        string
	keepDays   int
	retention  Retention
	now        func() time.Time
	daysPerRun int

	afterFirstBatch func()
	afterRename     func() error
}

// NewStore creates the archive directory and returns a store that writes below it.
func NewStore(pool *pgxpool.Pool, dir string, keepDays int, retention Retention) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := privateDir(abs); err != nil {
		return nil, err
	}
	return &Store{
		pool: pool, dir: abs, keepDays: keepDays, retention: retention,
		now: func() time.Time { return time.Now().UTC() }, daysPerRun: maxDaysPerRun,
	}, nil
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

// Run archives expired days, at most daysPerRun in one run, and removes files
// whose archive retention has passed. Another server holding the advisory lock
// makes the run a no-op.
func (s *Store) Run(ctx context.Context) (err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, advisoryLockKey).Scan(&locked); err != nil {
		return fmt.Errorf("take log archive lock: %w", err)
	}
	if !locked {
		return nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var unlocked bool
		if unlockErr := conn.QueryRow(unlockCtx, `SELECT pg_advisory_unlock($1)`, advisoryLockKey).Scan(&unlocked); unlockErr != nil {
			if err == nil {
				err = fmt.Errorf("release log archive lock: %w", unlockErr)
			}
		} else if !unlocked && err == nil {
			err = errors.New("release log archive lock: lock was not held")
		}
	}()

	now := s.now().UTC()
	budget := s.daysPerRun
	for _, table := range s.tables() {
		if budget == 0 {
			break
		}
		before := cutoffDay(now, table.retention)
		var used int
		used, err = table.archive(ctx, s, before, budget)
		if err != nil {
			return err
		}
		budget -= used
	}
	if err := s.deleteExpiredFiles(now); err != nil {
		return err
	}
	return nil
}

func cutoffDay(now time.Time, retention time.Duration) time.Time {
	cutoff := now.Add(-retention).UTC()
	return time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.UTC)
}

type archiveTable struct {
	name      string
	retention time.Duration
	archive   func(context.Context, *Store, time.Time, int) (int, error)
}

func (s *Store) tables() []archiveTable {
	return []archiveTable{
		{name: "audit_log", retention: s.retention.AuditLog, archive: func(ctx context.Context, s *Store, before time.Time, budget int) (int, error) {
			return archiveDays(ctx, s, auditSpec, before, budget)
		}},
		{name: "login_history", retention: s.retention.LoginHistory, archive: func(ctx context.Context, s *Store, before time.Time, budget int) (int, error) {
			return archiveDays(ctx, s, loginSpec, before, budget)
		}},
		{name: "redirect_hit_days", retention: s.retention.RedirectHits, archive: func(ctx context.Context, s *Store, before time.Time, budget int) (int, error) {
			return archiveDays(ctx, s, redirectHitsSpec, before, budget)
		}},
		{name: "not_found_events", retention: s.retention.NotFoundEvents, archive: func(ctx context.Context, s *Store, before time.Time, budget int) (int, error) {
			return archiveDays(ctx, s, notFoundSpec, before, budget)
		}},
	}
}

type tableSpec[T any] struct {
	name        string
	listDays    string
	initial     string
	key         func(T) string
	scanBatch   func(context.Context, pgx.Tx, time.Time, string, int) ([]T, error)
	deleteDay   func(context.Context, pgx.Tx, time.Time) error
	compareRows func(a, b T) bool
}

func archiveDays[T any](ctx context.Context, s *Store, spec tableSpec[T], before time.Time, budget int) (int, error) {
	rows, err := s.pool.Query(ctx, spec.listDays, before, budget)
	if err != nil {
		return 0, fmt.Errorf("list %s archive days: %w", spec.name, err)
	}
	days := []time.Time{}
	for rows.Next() {
		var day time.Time
		if err := rows.Scan(&day); err != nil {
			rows.Close()
			return 0, fmt.Errorf("list %s archive days: %w", spec.name, err)
		}
		days = append(days, day.UTC())
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("list %s archive days: %w", spec.name, err)
	}
	for _, day := range days {
		if err := archiveDay(ctx, s, spec, day); err != nil {
			return 0, err
		}
	}
	return len(days), nil
}

func archiveDay[T any](ctx context.Context, s *Store, spec tableSpec[T], day time.Time) error {
	dateName := "date=" + day.Format("2006-01-02")
	tableDir := filepath.Join(s.dir, spec.name)
	if err := privateDir(tableDir); err != nil {
		return fmt.Errorf("create %s archive directory: %w", spec.name, err)
	}
	dir := filepath.Join(tableDir, dateName)
	if err := privateDir(dir); err != nil {
		return fmt.Errorf("create %s archive directory: %w", spec.name, err)
	}
	final := filepath.Join(dir, "part-0.parquet")
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		tmp, err := os.CreateTemp(dir, ".part-0-*.parquet.tmp")
		if err != nil {
			return fmt.Errorf("create %s archive file: %w", spec.name, err)
		}
		tmpName := tmp.Name()
		closed := false
		renamed := false
		defer func() {
			if !closed {
				_ = tmp.Close()
			}
			if !renamed {
				_ = os.Remove(tmpName)
			}
		}()

		written, err := writeRows(ctx, s, tx, spec, day, tmp)
		if err != nil {
			return err
		}
		if err := tmp.Sync(); err != nil {
			return fmt.Errorf("sync %s archive file: %w", spec.name, err)
		}
		if err := tmp.Close(); err != nil {
			return fmt.Errorf("close %s archive file: %w", spec.name, err)
		}
		closed = true
		if written == 0 {
			return nil
		}
		count, err := parquetRowCount[T](tmpName)
		if err != nil {
			return fmt.Errorf("read back %s archive file: %w", spec.name, err)
		}
		if count != written {
			return fmt.Errorf("%s archive file holds %d rows after %d were written", spec.name, count, written)
		}
		if _, err := os.Stat(final); err == nil {
			same, err := parquetFilesEqual[T](tmpName, final, spec.compareRows)
			if err != nil {
				return fmt.Errorf("compare existing %s archive file: %w", spec.name, err)
			}
			if !same {
				return fmt.Errorf("%s archive file for %s already exists with different rows; refusing to replace it", spec.name, day.Format("2006-01-02"))
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("check existing %s archive file: %w", spec.name, err)
		}
		if err := os.Rename(tmpName, final); err != nil {
			return fmt.Errorf("rename %s archive file: %w", spec.name, err)
		}
		renamed = true
		if s.afterRename != nil {
			if err := s.afterRename(); err != nil {
				return err
			}
		}
		if err := spec.deleteDay(ctx, tx, day); err != nil {
			return fmt.Errorf("delete archived %s rows: %w", spec.name, err)
		}
		return nil
	})
}

func writeRows[T any](ctx context.Context, s *Store, tx pgx.Tx, spec tableSpec[T], day time.Time, file *os.File) (written int64, err error) {
	writer := parquet.NewGenericWriter[T](file,
		parquet.Compression(&zstd.Codec{}),
		parquet.MaxRowsPerRowGroup(batchSize),
	)
	defer func() {
		if closeErr := writer.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("write %s archive file: %w", spec.name, closeErr)
		}
	}()
	cursor := spec.initial
	first := true
	for {
		rows, err := spec.scanBatch(ctx, tx, day, cursor, batchSize)
		if err != nil {
			return written, fmt.Errorf("read %s rows for %s: %w", spec.name, day.Format("2006-01-02"), err)
		}
		if len(rows) > 0 {
			n, err := writer.Write(rows)
			if err != nil {
				return written, fmt.Errorf("write %s archive file: %w", spec.name, err)
			}
			if n != len(rows) {
				return written, fmt.Errorf("write %s archive file: wrote %d of %d rows", spec.name, n, len(rows))
			}
			written += int64(n)
			cursor = spec.key(rows[len(rows)-1])
		}
		if first && s.afterFirstBatch != nil {
			s.afterFirstBatch()
		}
		first = false
		if len(rows) < batchSize {
			return written, nil
		}
	}
}

func parquetRowCount[T any](path string) (count int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	reader := parquet.NewGenericReader[T](file)
	defer func() {
		if closeErr := reader.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	rows := make([]T, batchSize)
	for {
		n, readErr := reader.Read(rows)
		count += int64(n)
		if errors.Is(readErr, io.EOF) {
			return count, nil
		}
		if readErr != nil {
			return 0, readErr
		}
		if n == 0 {
			return 0, errors.New("parquet reader made no progress")
		}
	}
}

func parquetFilesEqual[T any](aPath, bPath string, equal func(a, b T) bool) (bool, error) {
	a, err := os.Open(aPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = a.Close() }()
	b, err := os.Open(bPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = b.Close() }()
	ra := parquet.NewGenericReader[T](a)
	rb := parquet.NewGenericReader[T](b)
	defer func() { _ = ra.Close() }()
	defer func() { _ = rb.Close() }()
	if ra.NumRows() != rb.NumRows() {
		return false, nil
	}
	abuf, bbuf := make([]T, batchSize), make([]T, batchSize)
	for {
		an, aerr := ra.Read(abuf)
		bn, berr := rb.Read(bbuf)
		if an != bn {
			return false, nil
		}
		for i := range an {
			if !equal(abuf[i], bbuf[i]) {
				return false, nil
			}
		}
		aEOF, bEOF := errors.Is(aerr, io.EOF), errors.Is(berr, io.EOF)
		if aEOF != bEOF {
			return false, nil
		}
		if aEOF {
			return true, nil
		}
		if aerr != nil {
			return false, aerr
		}
		if berr != nil {
			return false, berr
		}
		if an == 0 {
			return false, errors.New("parquet reader made no progress")
		}
	}
}

func timeEqual(a, b time.Time) bool { return a.Equal(b) }

func stringPtrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func auditRowsEqual(a, b auditRow) bool {
	return a.ID == b.ID && stringPtrEqual(a.UserID, b.UserID) && stringPtrEqual(a.ImpersonatorID, b.ImpersonatorID) &&
		a.Impersonated == b.Impersonated && stringPtrEqual(a.TokenID, b.TokenID) && a.TokenName == b.TokenName &&
		a.Via == b.Via && a.Action == b.Action && a.ObjectKind == b.ObjectKind && a.ObjectID == b.ObjectID &&
		a.ObjectName == b.ObjectName && stringPtrEqual(a.DraftID, b.DraftID) && a.Changes == b.Changes &&
		timeEqual(a.CreatedAt, b.CreatedAt) && timeEqual(a.UpdatedAt, b.UpdatedAt)
}

func loginRowsEqual(a, b loginRow) bool {
	return a.ID == b.ID && stringPtrEqual(a.UserID, b.UserID) && a.Email == b.Email && a.Success == b.Success &&
		a.Method == b.Method && timeEqual(a.CreatedAt, b.CreatedAt)
}

func hitRowsEqual(a, b hitRow) bool {
	return a.RedirectID == b.RedirectID && a.Day.Equal(b.Day) && a.Hits == b.Hits
}

func notFoundRowsEqual(a, b notFoundRow) bool {
	return a.Path == b.Path && a.Day.Equal(b.Day) && a.Hits == b.Hits
}

// deleteExpiredFiles removes only the archive files this store writes. Other
// files in the directory are left alone.
func (s *Store) deleteExpiredFiles(now time.Time) error {
	if s.keepDays == 0 {
		return nil
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
		root := filepath.Join(s.dir, table)
		entries, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s archives: %w", table, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dateText, ok := strings.CutPrefix(entry.Name(), "date=")
			if !ok {
				continue
			}
			day, err := time.Parse("2006-01-02", dateText)
			if err != nil {
				continue
			}
			if today.Before(day.AddDate(0, 0, s.keepDays)) {
				continue
			}
			if err := os.Remove(filepath.Join(root, entry.Name(), "part-0.parquet")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("delete expired %s archive: %w", table, err)
			}
		}
	}
	return nil
}
