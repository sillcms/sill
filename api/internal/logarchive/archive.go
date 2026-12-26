// Package logarchive moves expired log rows into Parquet files before deleting them.
package logarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

const (
	batchSize       = 500
	advisoryLockKey = int64(731758751884371)
)

var (
	partFileName = regexp.MustCompile(`^part-[0-9]+\.parquet$`)
	tempFileName = regexp.MustCompile(`^\.part-[0-9]+-.+\.parquet\.tmp$`)
)

// Retention is how long each table's rows stay only in PostgreSQL.
type Retention struct {
	AuditLog       time.Duration
	LoginHistory   time.Duration
	RedirectHits   time.Duration
	NotFoundEvents time.Duration
}

type Store struct {
	pool      *pgxpool.Pool
	dir       string
	root      fs.FileInfo // the directory at dir when the server started
	keepDays  int
	retention Retention
	now       func() time.Time
	syncDir   func(string) error

	afterFirstBatch func()
	afterRename     func() error
	afterDay        func()
}

// NewStore creates the archive directory and returns a store that writes below it.
func NewStore(pool *pgxpool.Pool, dir string, keepDays int, retention Retention) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	real, err := createRoot(abs, syncDirectory)
	if err != nil {
		return nil, err
	}
	rootInfo, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	return &Store{
		pool: pool, dir: real, root: rootInfo, keepDays: keepDays, retention: retention,
		now: func() time.Time { return time.Now().UTC() }, syncDir: syncDirectory,
	}, nil
}

// createRoot creates the archive directory and returns its path with symlinks
// resolved. Its parent must exist. Both are synced on every start, so a power
// failure cannot take a new archive away after the first rows are deleted.
func createRoot(path string, syncDir func(string) error) (string, error) {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if err := privateDir(root); err != nil {
		return "", err
	}
	for _, dir := range []string{root, filepath.Dir(root)} {
		if err := syncDir(dir); err != nil {
			return "", fmt.Errorf("sync log archive directory: %w", err)
		}
	}
	return root, nil
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

// subDir creates a private directory below an existing one. It refuses a link,
// which could lead into a directory that is served publicly.
func subDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", filepath.Base(path))
	}
	return os.Chmod(path, 0o700)
}

// checkRoot fails when the archive directory is not the one the server started
// with. After an unmount, files would land on the disk below and rows would
// leave PostgreSQL for an archive that the next mount hides.
func (s *Store) checkRoot() error {
	info, err := os.Stat(s.dir)
	if err != nil {
		return fmt.Errorf("log archive directory: %w", err)
	}
	if !os.SameFile(info, s.root) {
		return errors.New("log archive directory was replaced since the server started; restart the server to use the new one")
	}
	return nil
}

func syncDirectory(path string) (err error) {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := dir.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	return dir.Sync()
}

// Run archives expired days and removes files whose archive retention has
// passed. Another server holding the advisory lock makes the run a no-op.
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

	if err := s.checkRoot(); err != nil {
		return err
	}
	var errs []error
	if err := s.removeTempFiles(); err != nil {
		errs = append(errs, fmt.Errorf("remove interrupted log archive files: %w", err))
	}
	now := s.now().UTC()
	if err := s.archiveExpired(ctx, conn, now); err != nil {
		errs = append(errs, err)
	}
	if err := s.deleteExpiredFiles(now); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func cutoffDay(now time.Time, retention time.Duration) time.Time {
	cutoff := now.Add(-retention).UTC()
	return time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.UTC)
}

func utcDay(at time.Time) time.Time {
	at = at.UTC()
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
}

func dayBounds(day time.Time) (start, end time.Time) {
	start = utcDay(day)
	return start, start.AddDate(0, 0, 1)
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type txBeginner interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

type archiveTable struct {
	name       string
	retention  time.Duration
	nextDay    func(context.Context, rowQuerier, time.Time) (time.Time, bool, error)
	archiveDay func(context.Context, *Store, txBeginner, time.Time) error
}

func tableArchive[T any](spec tableSpec[T], retention time.Duration) archiveTable {
	return archiveTable{
		name:      spec.name,
		retention: retention,
		nextDay: func(ctx context.Context, q rowQuerier, after time.Time) (time.Time, bool, error) {
			query := spec.firstDay
			args := []any{}
			if !after.IsZero() {
				query = spec.nextDay
				args = append(args, after)
			}
			var at time.Time
			err := q.QueryRow(ctx, query, args...).Scan(&at)
			if errors.Is(err, pgx.ErrNoRows) {
				return time.Time{}, false, nil
			}
			if err != nil {
				return time.Time{}, false, err
			}
			return at, true, nil
		},
		archiveDay: func(ctx context.Context, s *Store, db txBeginner, day time.Time) error {
			return archiveOneDay(ctx, s, db, spec, day)
		},
	}
}

func (s *Store) tables() []archiveTable {
	return []archiveTable{
		tableArchive(auditSpec, s.retention.AuditLog),
		tableArchive(loginSpec, s.retention.LoginHistory),
		tableArchive(redirectHitsSpec, s.retention.RedirectHits),
		tableArchive(notFoundSpec, s.retention.NotFoundEvents),
	}
}

type tableState struct {
	table archiveTable
	after time.Time
	done  bool
}

func (s *Store) archiveExpired(ctx context.Context, conn *pgxpool.Conn, now time.Time) error {
	tables := s.tables()
	states := make([]tableState, 0, len(tables))
	for _, table := range tables {
		states = append(states, tableState{table: table})
	}
	var errs []error
	for {
		progress := false
		deadline := false
		for i := range states {
			state := &states[i]
			if state.done {
				continue
			}
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					deadline = true
					break
				}
				errs = append(errs, ctx.Err())
				return errors.Join(errs...)
			}
			at, ok, err := state.table.nextDay(ctx, conn, state.after)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					deadline = true
					break
				}
				errs = append(errs, fmt.Errorf("list %s archive days: %w", state.table.name, err))
				state.done = true
				continue
			}
			if !ok {
				state.done = true
				continue
			}
			day := utcDay(at)
			if !day.Before(cutoffDay(now, state.table.retention)) {
				state.done = true
				continue
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				deadline = true
				break
			}
			if err := state.table.archiveDay(ctx, s, conn, day); err != nil {
				errs = append(errs, fmt.Errorf("archive %s rows for %s: %w", state.table.name, day.Format("2006-01-02"), err))
			}
			state.after = day.AddDate(0, 0, 1)
			progress = true
			if s.afterDay != nil {
				s.afterDay()
			}
		}
		if deadline {
			return errors.Join(errs...)
		}
		if !progress {
			return errors.Join(errs...)
		}
	}
}

type rowCursor struct {
	at    time.Time
	key   string
	valid bool
}

type tableSpec[T any] struct {
	name        string
	firstDay    string
	nextDay     string
	key         func(T) rowCursor
	scanBatch   func(context.Context, pgx.Tx, time.Time, rowCursor, int) ([]T, error)
	deleteDay   func(context.Context, pgx.Tx, time.Time) (int64, error)
	compareRows func(a, b T) bool
}

func archiveOneDay[T any](ctx context.Context, s *Store, db txBeginner, spec tableSpec[T], day time.Time) error {
	dateName := "date=" + day.Format("2006-01-02")
	tableDir := filepath.Join(s.dir, spec.name)
	if err := s.checkRoot(); err != nil {
		return err
	}
	if err := subDir(tableDir); err != nil {
		return fmt.Errorf("create %s archive directory: %w", spec.name, err)
	}
	dir := filepath.Join(tableDir, dateName)
	if err := subDir(dir); err != nil {
		return fmt.Errorf("create %s archive directory: %w", spec.name, err)
	}
	return pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		tmp, err := os.CreateTemp(dir, ".part-0-*.parquet.tmp")
		if err != nil {
			return fmt.Errorf("create %s archive file: %w", spec.name, err)
		}
		tmpName := tmp.Name()
		closed := false
		removeTmp := true
		defer func() {
			if !closed {
				_ = tmp.Close()
			}
			if removeTmp {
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
		parts, nextPart, err := archiveParts(dir)
		if err != nil {
			return fmt.Errorf("list existing %s archive files: %w", spec.name, err)
		}
		matched := false
		for _, part := range parts {
			same, err := parquetFilesEqual[T](tmpName, part, spec.compareRows)
			var damaged damagedPartError
			if errors.As(err, &damaged) {
				// The rows go to the next part, so one bad file cannot keep them in
				// PostgreSQL past their retention.
				slog.WarnContext(ctx, "log archive part cannot be read", "event", "log_archive.part_damaged",
					"table", spec.name, "date", dateName, "part", filepath.Base(part), "err", err)
				continue
			}
			if err != nil {
				return fmt.Errorf("compare existing %s archive file: %w", spec.name, err)
			}
			if same {
				matched = true
				break
			}
		}
		if !matched {
			final := filepath.Join(dir, "part-"+strconv.Itoa(nextPart)+".parquet")
			if err := os.Link(tmpName, final); err != nil {
				return fmt.Errorf("rename %s archive file: %w", spec.name, err)
			}
			if err := os.Remove(tmpName); err != nil {
				return fmt.Errorf("remove temporary %s archive file: %w", spec.name, err)
			}
			removeTmp = false
		}
		// The parents every time: an earlier run may have created a directory and
		// stopped before it was synced.
		for _, path := range []string{dir, tableDir, s.dir} {
			if err := s.syncDir(path); err != nil {
				return fmt.Errorf("sync log archive directory %s: %w", filepath.Base(path), err)
			}
		}
		if !matched && s.afterRename != nil {
			if err := s.afterRename(); err != nil {
				return err
			}
		}
		if err := s.checkRoot(); err != nil {
			return err
		}
		deleted, err := spec.deleteDay(ctx, tx, day)
		if err != nil {
			return fmt.Errorf("delete archived %s rows: %w", spec.name, err)
		}
		if deleted != written {
			return fmt.Errorf("delete archived %s rows: deleted %d rows after writing %d", spec.name, deleted, written)
		}
		return nil
	})
}

func archiveParts(dir string) (parts []string, next int, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !partFileName.MatchString(entry.Name()) {
			continue
		}
		numberText := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "part-"), ".parquet")
		number, err := strconv.Atoi(numberText)
		if err != nil {
			continue
		}
		parts = append(parts, filepath.Join(dir, entry.Name()))
		if number >= next {
			next = number + 1
		}
	}
	return parts, next, nil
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
	var cursor rowCursor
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

// damagedPartError reports an existing archive part that is not readable Parquet.
type damagedPartError struct{ err error }

func (e damagedPartError) Error() string { return "damaged archive part: " + e.err.Error() }
func (e damagedPartError) Unwrap() error { return e.err }

func openParquet(file *os.File) (*parquet.File, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	return parquet.OpenFile(file, info.Size())
}

// parquetFilesEqual compares a new archive file with an existing part. It
// returns a damagedPartError when the part cannot be read.
func parquetFilesEqual[T any](aPath, bPath string, equal func(a, b T) bool) (same bool, err error) {
	// The library panics on some damaged files instead of returning an error.
	defer func() {
		if p := recover(); p != nil {
			same, err = false, damagedPartError{fmt.Errorf("parquet reader panic: %v", p)}
		}
	}()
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
	fa, err := openParquet(a)
	if err != nil {
		return false, err
	}
	fb, err := openParquet(b)
	if err != nil {
		return false, damagedPartError{err}
	}
	if fa.NumRows() != fb.NumRows() {
		return false, nil
	}
	ra := parquet.NewGenericReader[T](fa)
	rb := parquet.NewGenericReader[T](fb)
	defer func() { _ = ra.Close() }()
	defer func() { _ = rb.Close() }()
	abuf, bbuf := make([]T, batchSize), make([]T, batchSize)
	for {
		an, aerr := ra.Read(abuf)
		bn, berr := rb.Read(bbuf)
		if aerr != nil && !errors.Is(aerr, io.EOF) {
			return false, aerr
		}
		if berr != nil && !errors.Is(berr, io.EOF) {
			return false, damagedPartError{berr}
		}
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

func (s *Store) removeTempFiles() error {
	var errs []error
	if err := filepath.WalkDir(s.dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			errs = append(errs, walkErr)
			return nil
		}
		if entry.IsDir() || !tempFileName.MatchString(entry.Name()) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			errs = append(errs, err)
		}
		return nil
	}); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// deleteExpiredFiles removes only the archive files this store writes. Other
// files in the directory are left alone. A file's age counts from when it was
// written: rows are already past their table's retention at that point, so the
// date in the path would delete a file in the run that wrote it.
func (s *Store) deleteExpiredFiles(now time.Time) error {
	if s.keepDays == 0 {
		return nil
	}
	oldest := now.AddDate(0, 0, -s.keepDays)
	var errs []error
	for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
		root := filepath.Join(s.dir, table)
		entries, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s archives: %w", table, err))
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dateText, ok := strings.CutPrefix(entry.Name(), "date=")
			if !ok {
				continue
			}
			if _, err := time.Parse("2006-01-02", dateText); err != nil {
				continue
			}
			dayDir := filepath.Join(root, entry.Name())
			files, err := os.ReadDir(dayDir)
			if err != nil {
				errs = append(errs, fmt.Errorf("read %s archive: %w", table, err))
				continue
			}
			for _, file := range files {
				if file.IsDir() || !partFileName.MatchString(file.Name()) {
					continue
				}
				info, err := file.Info()
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						errs = append(errs, fmt.Errorf("read %s archive: %w", table, err))
					}
					continue
				}
				if info.ModTime().After(oldest) {
					continue
				}
				if err := os.Remove(filepath.Join(dayDir, file.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
					errs = append(errs, fmt.Errorf("delete expired %s archive: %w", table, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}
