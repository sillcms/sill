// Package logarchive moves expired log rows into Parquet files before deleting them.
package logarchive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path"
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
	dirBatchSize    = 32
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
	afterDirBatch   func()
	beforeFile      func()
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
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	return root.Close()
}

// openRoot opens the archive directory and checks it as checkRoot describes.
// Work through the result stays in that directory when the path is replaced.
func (s *Store) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, fmt.Errorf("log archive directory: %w", err)
	}
	info, err := root.Stat(".")
	if err == nil && !os.SameFile(info, s.root) {
		err = errors.New("replaced since the server started; restart the server to use the new one")
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("log archive directory: %w", err), root.Close())
	}
	return root, nil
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
	var cleanup fileCleanup
	tempCleanup, err := s.removeTempFiles(ctx)
	cleanup.add(tempCleanup)
	if err != nil {
		errs = append(errs, fmt.Errorf("remove interrupted log archive files: %w", err))
	}
	now := s.now().UTC()
	expiredCleanup, err := s.deleteExpiredFiles(ctx, now)
	cleanup.add(expiredCleanup)
	if err != nil {
		errs = append(errs, err)
	}
	cleanup.warn(ctx)
	if err := s.archiveExpired(ctx, conn, now); err != nil {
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

type txBeginner interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

type archiveTable struct {
	name       string
	retention  time.Duration
	nextDay    func(ctx context.Context, db txBeginner, after, stop time.Time) (time.Time, bool, error)
	archiveDay func(ctx context.Context, s *Store, db txBeginner, day, stop time.Time) error
}

func tableArchive[T any](spec tableSpec[T], retention time.Duration) archiveTable {
	return archiveTable{
		name:      spec.name,
		retention: retention,
		nextDay: func(ctx context.Context, db txBeginner, after, stop time.Time) (time.Time, bool, error) {
			query := spec.firstDay
			args := []any{}
			if !after.IsZero() {
				query = spec.nextDay
				args = append(args, after)
			}
			var at time.Time
			err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
				if err := limitStatement(ctx, tx, stop); err != nil {
					return err
				}
				return tx.QueryRow(ctx, query, args...).Scan(&at)
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return time.Time{}, false, nil
			}
			if err != nil {
				return time.Time{}, false, err
			}
			return at, true, nil
		},
		archiveDay: func(ctx context.Context, s *Store, db txBeginner, day, stop time.Time) error {
			return archiveOneDay(ctx, s, db, spec, day, stop)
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

// tablesInTurn starts with another table every day. The first day of a run gets
// the most time, so each table regularly gets that much.
func (s *Store) tablesInTurn(now time.Time) []archiveTable {
	tables := s.tables()
	first := int(now.Unix()/int64((24*time.Hour).Seconds())) % len(tables)
	return append(tables[first:], tables[:first]...)
}

type tableState struct {
	table archiveTable
	after time.Time
	done  bool
}

func (s *Store) archiveExpired(ctx context.Context, conn *pgxpool.Conn, now time.Time) error {
	tables := s.tablesInTurn(now)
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
			// One day may use half of the time that is left. Otherwise a day that
			// never fits would keep the other tables from being archived, on every run.
			var stop time.Time
			if deadline, ok := ctx.Deadline(); ok {
				stop = time.Now().Add(time.Until(deadline) / 2)
			}
			at, ok, err := state.table.nextDay(ctx, conn, state.after, stop)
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
			if err := state.table.archiveDay(ctx, s, conn, day, stop); err != nil {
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
	name      string
	firstDay  string
	nextDay   string
	key       func(T) rowCursor
	scanBatch func(context.Context, pgx.Tx, time.Time, rowCursor, int) ([]T, error)
	deleteDay func(context.Context, pgx.Tx, time.Time) (int64, error)
}

// limitStatement lets the next statement run until stop, when stop is set.
// PostgreSQL ends it then and the connection stays usable. A canceled context
// would close the connection, which also holds the archive lock.
func limitStatement(ctx context.Context, tx pgx.Tx, stop time.Time) error {
	if stop.IsZero() {
		return nil
	}
	left := time.Until(stop).Milliseconds()
	if left <= 0 {
		return errors.New("the day takes more than its share of the run")
	}
	_, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, strconv.FormatInt(left, 10))
	return err
}

func archiveOneDay[T any](ctx context.Context, s *Store, db txBeginner, spec tableSpec[T], day, stop time.Time) error {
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

		written, writtenSum, err := writeRows(ctx, s, tx, spec, day, stop, tmp)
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
		count, readSum, err := readBack[T](tmpName)
		if err != nil {
			return fmt.Errorf("read back %s archive file: %w", spec.name, err)
		}
		if count != written {
			return fmt.Errorf("%s archive file holds %d rows after %d were written", spec.name, count, written)
		}
		if !bytes.Equal(readSum, writtenSum) {
			return fmt.Errorf("%s archive file does not hold the rows that were written", spec.name)
		}
		parts, nextPart, err := archiveParts(dir)
		if err != nil {
			return fmt.Errorf("list existing %s archive files: %w", spec.name, err)
		}
		matched := false
		for _, part := range parts {
			same, err := filesEqual(tmpName, part)
			if err != nil {
				// The rows go to the next part, so one bad file cannot keep them in
				// PostgreSQL past their retention.
				slog.WarnContext(ctx, "log archive part cannot be read", "event", "log_archive.part_unreadable",
					"table", spec.name, "date", dateName, "part", filepath.Base(part), "err", err)
				continue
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
		if err := limitStatement(ctx, tx, stop); err != nil {
			return fmt.Errorf("delete archived %s rows: %w", spec.name, err)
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
		if !partFileName.MatchString(entry.Name()) {
			continue
		}
		numberText := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "part-"), ".parquet")
		number, err := strconv.Atoi(numberText)
		if err != nil {
			continue
		}
		if number >= next {
			next = number + 1
		}
		// A link may lead to storage that goes away, so it never counts as the archive.
		if entry.Type().IsRegular() {
			parts = append(parts, filepath.Join(dir, entry.Name()))
		}
	}
	return parts, next, nil
}

func newWriter[T any](w io.Writer) *parquet.GenericWriter[T] {
	return parquet.NewGenericWriter[T](w,
		parquet.Compression(&zstd.Codec{}),
		parquet.MaxRowsPerRowGroup(batchSize),
	)
}

func writeRows[T any](ctx context.Context, s *Store, tx pgx.Tx, spec tableSpec[T], day, stop time.Time, file *os.File) (written int64, sum []byte, err error) {
	writer := newWriter[T](file)
	defer func() {
		if closeErr := writer.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("write %s archive file: %w", spec.name, closeErr)
		}
	}()
	digest := sha256.New()
	var cursor rowCursor
	first := true
	for {
		if err := limitStatement(ctx, tx, stop); err != nil {
			return written, nil, fmt.Errorf("read %s rows for %s: %w", spec.name, day.Format("2006-01-02"), err)
		}
		rows, err := spec.scanBatch(ctx, tx, day, cursor, batchSize)
		if err != nil {
			return written, nil, fmt.Errorf("read %s rows for %s: %w", spec.name, day.Format("2006-01-02"), err)
		}
		if len(rows) > 0 {
			n, err := writer.Write(rows)
			if err != nil {
				return written, nil, fmt.Errorf("write %s archive file: %w", spec.name, err)
			}
			if n != len(rows) {
				return written, nil, fmt.Errorf("write %s archive file: wrote %d of %d rows", spec.name, n, len(rows))
			}
			if err := addRows(digest, rows); err != nil {
				return written, nil, err
			}
			written += int64(n)
			cursor = spec.key(rows[len(rows)-1])
		}
		if first && s.afterFirstBatch != nil {
			s.afterFirstBatch()
		}
		first = false
		if len(rows) < batchSize {
			return written, digest.Sum(nil), nil
		}
	}
}

// addRows adds the values of rows to a digest, which tells whether the rows read
// back from a file are the ones written to it.
func addRows[T any](digest hash.Hash, rows []T) error {
	encoder := json.NewEncoder(digest)
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			return err
		}
	}
	return nil
}

func readBack[T any](path string) (count int64, sum []byte, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return 0, nil, err
	}
	// The reader panics on a file it cannot open; OpenFile returns the error.
	parquetFile, err := parquet.OpenFile(file, info.Size())
	if err != nil {
		return 0, nil, err
	}
	reader := parquet.NewGenericReader[T](parquetFile)
	defer func() {
		if closeErr := reader.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	digest := sha256.New()
	rows := make([]T, batchSize)
	for {
		clear(rows)
		n, readErr := reader.Read(rows)
		count += int64(n)
		if err := addRows(digest, rows[:n]); err != nil {
			return 0, nil, err
		}
		if errors.Is(readErr, io.EOF) {
			return count, digest.Sum(nil), nil
		}
		if readErr != nil {
			return 0, nil, readErr
		}
		if n == 0 {
			return 0, nil, errors.New("parquet reader made no progress")
		}
	}
}

// filesEqual compares the bytes of two files. Existing parts are never parsed:
// a damaged one can make the Parquet library use all memory or loop for ever.
func filesEqual(aPath, bPath string) (bool, error) {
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
	aInfo, err := a.Stat()
	if err != nil {
		return false, err
	}
	bInfo, err := b.Stat()
	if err != nil {
		return false, err
	}
	if aInfo.Size() != bInfo.Size() {
		return false, nil
	}
	abuf, bbuf := make([]byte, 64<<10), make([]byte, 64<<10)
	for left := aInfo.Size(); left > 0; {
		n := min(left, int64(len(abuf)))
		if _, err := io.ReadFull(a, abuf[:n]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(b, bbuf[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(abuf[:n], bbuf[:n]) {
			return false, nil
		}
		left -= n
	}
	return true, nil
}

// dayDirs lists the directories this store writes files in, relative to root.
func (s *Store) dayDirs(ctx context.Context, root *os.Root) (dirs []string, err error) {
	var errs []error
	for _, table := range s.tables() {
		if ctx.Err() != nil {
			break
		}
		info, err := root.Lstat(table.name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil && !info.IsDir() {
			err = errors.New("not a directory")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s archives: %w", table.name, err))
			continue
		}
		entries, err := fs.ReadDir(root.FS(), table.name)
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s archives: %w", table.name, err))
			continue
		}
		for _, entry := range entries {
			dateText, ok := strings.CutPrefix(entry.Name(), "date=")
			if !ok || !entry.IsDir() {
				continue
			}
			if _, err := time.Parse("2006-01-02", dateText); err != nil {
				continue
			}
			dirs = append(dirs, path.Join(table.name, entry.Name()))
		}
	}
	return dirs, errors.Join(errs...)
}

type fileCleanup struct {
	directories int
	files       int
	removed     int
	cutShort    bool
}

func (c *fileCleanup) add(other fileCleanup) {
	c.directories = max(c.directories, other.directories)
	c.files += other.files
	c.removed += other.removed
	c.cutShort = c.cutShort || other.cutShort
}

func (c fileCleanup) warn(ctx context.Context) {
	if !c.cutShort {
		return
	}
	slog.WarnContext(ctx, "log archive file cleanup stopped early", "event", "log_archive.file_cleanup_cut_short",
		"directories", c.directories, "files", c.files, "removed", c.removed)
}

// ReadDir on a directory inside an os.Root stats each entry as it reads it.
// On Linux and macOS the entry is already consumed when that fstatat fails, so
// reading can continue; a readdir error is a failure of the directory stream.
// https://github.com/sillcms/sill/issues/1160
func entryDetailsError(err error) bool {
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && pathErr.Op == "fstatat"
}

func joinDirEntryErrors(errs []error) error {
	var kept []error
	entryErrors := 0
	for _, err := range errs {
		if !entryDetailsError(err) {
			kept = append(kept, err)
			continue
		}
		entryErrors++
		if entryErrors <= 3 {
			kept = append(kept, err)
		}
	}
	if entryErrors > 3 {
		kept = append(kept, fmt.Errorf("%d more errors reading entries", entryErrors-3))
	}
	return errors.Join(kept...)
}

func (s *Store) readDirEntries(ctx context.Context, root *os.Root, dir string) ([]fs.DirEntry, error) {
	handle, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()
	var entries []fs.DirEntry
	var errs []error
	for {
		if ctx.Err() != nil {
			return nil, joinDirEntryErrors(errs)
		}
		batch, readErr := handle.ReadDir(dirBatchSize)
		if s.afterDirBatch != nil {
			s.afterDirBatch()
		}
		entries = append(entries, batch...)
		fatal := readErr != nil && !errors.Is(readErr, io.EOF) && !entryDetailsError(readErr)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			errs = append(errs, readErr)
		}
		if ctx.Err() != nil {
			return nil, joinDirEntryErrors(errs)
		}
		if errors.Is(readErr, io.EOF) || fatal {
			break
		}
	}
	return entries, joinDirEntryErrors(errs)
}

// removeFiles removes the files in the store's directories whose name matches
// and that expired accepts. Other files are left alone.
// It uses at most an eighth of the time that is left, so that many files or a
// slow disk leave time for archiving. The order is random, so that every
// directory gets its turn when a run never reaches all of them.
func (s *Store) removeFiles(ctx context.Context, name *regexp.Regexp, expired func(fs.FileInfo) bool) (fileCleanup, error) {
	var cleanup fileCleanup
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/8)
		defer cancel()
	}
	root, err := s.openRoot()
	if err != nil {
		return cleanup, err
	}
	defer func() { _ = root.Close() }()
	dirs, err := s.dayDirs(ctx, root)
	cleanup.directories = len(dirs)
	cleanup.cutShort = errors.Is(ctx.Err(), context.DeadlineExceeded)
	errs := []error{err}
	rand.Shuffle(len(dirs), func(i, j int) { dirs[i], dirs[j] = dirs[j], dirs[i] })
	for _, dir := range dirs {
		if ctx.Err() != nil {
			cleanup.cutShort = errors.Is(ctx.Err(), context.DeadlineExceeded)
			break
		}
		// Entries are collected before any file in the directory is removed:
		// deleting while a directory stream is open can move entries the stream
		// has not reached on Linux and macOS.
		// https://github.com/sillcms/sill/issues/1160
		files, err := s.readDirEntries(ctx, root, dir)
		if err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			cleanup.cutShort = errors.Is(ctx.Err(), context.DeadlineExceeded)
			break
		}
		for _, file := range files {
			if ctx.Err() != nil {
				cleanup.cutShort = errors.Is(ctx.Err(), context.DeadlineExceeded)
				break
			}
			if s.beforeFile != nil {
				s.beforeFile()
			}
			if file.IsDir() || !name.MatchString(file.Name()) {
				continue
			}
			cleanup.files++
			info, err := file.Info()
			if err == nil && expired(info) {
				err = root.Remove(path.Join(dir, file.Name()))
				if err == nil {
					cleanup.removed++
				}
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return cleanup, errors.Join(errs...)
}

func (s *Store) removeTempFiles(ctx context.Context) (fileCleanup, error) {
	return s.removeFiles(ctx, tempFileName, func(fs.FileInfo) bool { return true })
}

// deleteExpiredFiles removes old archive files. A file's age counts from when it
// was written: rows are already past their table's retention at that point, so
// the date in the path would delete a file in the run that wrote it.
func (s *Store) deleteExpiredFiles(ctx context.Context, now time.Time) (fileCleanup, error) {
	if s.keepDays == 0 {
		return fileCleanup{}, nil
	}
	oldest := now.AddDate(0, 0, -s.keepDays)
	cleanup, err := s.removeFiles(ctx, partFileName, func(info fs.FileInfo) bool { return !info.ModTime().After(oldest) })
	if err != nil {
		return cleanup, fmt.Errorf("delete expired log archive files: %w", err)
	}
	return cleanup, nil
}
