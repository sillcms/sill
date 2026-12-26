package logarchive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"

	"gocms/api/internal/testdb"
)

func testStore(t *testing.T, keepDays int) (*Store, *pgxpool.Pool, time.Time) {
	t.Helper()
	pool := testdb.Open(t)
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(pool, filepath.Join(t.TempDir(), "archive"), keepDays, Retention{
		AuditLog: 24 * time.Hour, LoginHistory: 24 * time.Hour,
		RedirectHits: 24 * time.Hour, NotFoundEvents: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("new archive store: %v", err)
	}
	store.now = func() time.Time { return now }
	return store, pool, now
}

func oldDay(now time.Time) time.Time { return now.AddDate(0, 0, -2).Truncate(24 * time.Hour) }

func insertOldRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, day time.Time) (auditID, loginID, redirectID uuid.UUID, notFoundPath string) {
	t.Helper()
	auditID, loginID, redirectID = uuid.New(), uuid.New(), uuid.New()
	notFoundPath = "/missing-" + strings.ReplaceAll(uuid.NewString(), "-", "") + "/"
	at := day.Add(13 * time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, user_id, impersonated, token_name, via, action, object_kind, object_id, object_name, changes, created_at, updated_at)
		VALUES ($1, NULL, false, '', 'admin', 'entries.save', 'entry', 'entry-1', 'Entry', 2, $2, $2)`, auditID, at); err != nil {
		t.Fatalf("insert audit row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, user_id, email, success, ip_address, client_key, user_agent, method, created_at)
		VALUES ($1, NULL, 'person@example.test', true, '192.0.2.10', 'client-secret', 'browser', 'password', $2)`, loginID, at); err != nil {
		t.Fatalf("insert login row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 301)`, redirectID, "/from-"+redirectID.String()+"/"); err != nil {
		t.Fatalf("insert redirect: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirect_hit_days (redirect_id, day, hits) VALUES ($1, $2, 7)`, redirectID, day); err != nil {
		t.Fatalf("insert redirect hits: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits) VALUES ($1, 3)`, notFoundPath); err != nil {
		t.Fatalf("insert not-found path: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_events (path, day, hits) VALUES ($1, $2, 3)`, notFoundPath, day); err != nil {
		t.Fatalf("insert not-found event: %v", err)
	}
	return auditID, loginID, redirectID, notFoundPath
}

func archivePath(store *Store, table string, day time.Time) string {
	return filepath.Join(store.dir, table, "date="+day.Format("2006-01-02"), "part-0.parquet")
}

func countRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func readRows[T any](t *testing.T, path string) []T {
	t.Helper()
	rows, err := parquet.ReadFile[T](path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return rows
}

func schemaFields(t *testing.T, path string) []string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	reader := parquet.NewGenericReader[loginRow](file)
	fields := []string{}
	for _, field := range reader.Schema().Fields() {
		fields = append(fields, field.Name())
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestParquetColumnTypes(t *testing.T) {
	auditSchema := parquet.SchemaOf(new(auditRow)).String()
	for _, want := range []string{
		"required binary id (STRING)",
		"required int64 created_at (TIMESTAMP(isAdjustedToUTC=true,unit=MICROS))",
		"required int64 updated_at (TIMESTAMP(isAdjustedToUTC=true,unit=MICROS))",
	} {
		if !strings.Contains(auditSchema, want) {
			t.Errorf("audit schema misses %q:\n%s", want, auditSchema)
		}
	}
	if hitSchema := parquet.SchemaOf(new(hitRow)).String(); !strings.Contains(hitSchema, "required int32 day (DATE)") {
		t.Errorf("hit schema has no DATE day:\n%s", hitSchema)
	}
}

func TestRunArchivesExpiredRowsAndKeepsRecentRows(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	auditID, loginID, redirectID, path := insertOldRows(t, ctx, pool, day)

	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	for table, want := range map[string]int{"audit_log": 0, "login_history": 0, "redirect_hit_days": 0, "not_found_events": 0} {
		if got := countRows(t, ctx, pool, table); got != want {
			t.Errorf("%s rows = %d, want %d", table, got, want)
		}
	}
	auditRows := readRows[auditRow](t, archivePath(store, "audit_log", day))
	if len(auditRows) != 1 || auditRows[0].ID != auditID.String() || auditRows[0].Action != "entries.save" || auditRows[0].Changes != 2 {
		t.Fatalf("audit archive rows = %+v", auditRows)
	}
	logins := readRows[loginRow](t, archivePath(store, "login_history", day))
	if len(logins) != 1 || logins[0].ID != loginID.String() || logins[0].Email != "person@example.test" || logins[0].Method != "password" {
		t.Fatalf("login archive rows = %+v", logins)
	}
	fields := schemaFields(t, archivePath(store, "login_history", day))
	for _, private := range []string{"ip_address", "client_key", "user_agent"} {
		for _, field := range fields {
			if field == private {
				t.Fatalf("login archive has private column %s in %v", private, fields)
			}
		}
	}
	hits := readRows[hitRow](t, archivePath(store, "redirect_hit_days", day))
	if len(hits) != 1 || hits[0].RedirectID != redirectID.String() || hits[0].Hits != 7 {
		t.Fatalf("redirect hit archive rows = %+v", hits)
	}
	events := readRows[notFoundRow](t, archivePath(store, "not_found_events", day))
	if len(events) != 1 || events[0].Path != path || events[0].Hits != 3 {
		t.Fatalf("not-found archive rows = %+v", events)
	}

	rootInfo, err := os.Stat(store.dir)
	if err != nil {
		t.Fatalf("stat archive root: %v", err)
	}
	if rootInfo.Mode().Perm() != 0o700 {
		t.Errorf("archive root mode = %o, want 700", rootInfo.Mode().Perm())
	}
	for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
		file := archivePath(store, table, day)
		info, err := os.Stat(file)
		if err != nil {
			t.Fatalf("stat %s archive: %v", table, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s archive mode = %o, want 600", table, info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Dir(file))
		if err != nil {
			t.Errorf("stat %s directory: %v", table, err)
		} else if dirInfo.Mode().Perm() != 0o700 {
			t.Errorf("%s directory mode = %o, want 700", table, dirInfo.Mode().Perm())
		}
		open, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		parquetFile, err := parquet.OpenFile(open, info.Size())
		if err != nil {
			_ = open.Close()
			t.Fatalf("open %s parquet metadata: %v", table, err)
		}
		for _, rowGroup := range parquetFile.Metadata().RowGroups {
			for _, column := range rowGroup.Columns {
				if column.MetaData.Codec != format.Zstd {
					t.Errorf("%s compression = %s, want ZSTD", table, column.MetaData.Codec)
				}
			}
		}
		_ = open.Close()
	}

	// Rows from the cutoff day are not archived yet: part of that day is still inside retention.
	insertOldRows(t, ctx, pool, now.AddDate(0, 0, -1).Truncate(24*time.Hour))
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second archive run: %v", err)
	}
	for table, want := range map[string]int{"audit_log": 1, "login_history": 1, "redirect_hit_days": 1, "not_found_events": 1} {
		if got := countRows(t, ctx, pool, table); got != want {
			t.Errorf("%s cutoff-day rows = %d, want %d", table, got, want)
		}
	}
}

func TestRunTwiceKeepsOneFileWithTheSameRows(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	if err := store.Run(ctx); err != nil {
		t.Fatalf("first run: %v", err)
	}
	path := archivePath(store, "audit_log", day)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("second run changed the archive file")
	}
	matches, err := filepath.Glob(filepath.Join(store.dir, "audit_log", "date="+day.Format("2006-01-02"), "*.parquet"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("archive files = %v, %v; want one", matches, err)
	}
}

func TestStopBetweenRenameAndDeleteIsCompletedByTheNextRun(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	store.afterRename = func() error { return errors.New("stopped") }
	if err := store.Run(ctx); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("first run err = %v, want the injected stop", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows after the stop = %d, want 1", got)
	}
	store.afterRename = nil
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows after the second run = %d, want 0", got)
	}
	if rows := readRows[auditRow](t, archivePath(store, "audit_log", day)); len(rows) != 1 {
		t.Fatalf("archive rows = %+v, want the original row", rows)
	}
}

func TestUnwritableDirectoryDeletesNothing(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	insertOldRows(t, ctx, pool, oldDay(now))
	if err := os.Chmod(store.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := store.Run(ctx)
	_ = os.Chmod(store.dir, 0o700)
	if err == nil {
		t.Fatal("archive run succeeded in an unwritable directory")
	}
	for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
		if got := countRows(t, ctx, pool, table); got != 1 {
			t.Errorf("%s rows = %d, want the failed write to delete nothing", table, got)
		}
	}
}

func TestExistingFileWithMoreRowsIsNotReplacedOrDeletedFrom(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	auditID, _, _, _ := insertOldRows(t, ctx, pool, day)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, impersonated, token_name, via, action, object_kind, object_id, object_name, changes, created_at, updated_at)
		VALUES ($1, false, '', 'admin', 'entries.create', 'entry', 'entry-2', 'Other', 1, $2, $2)`, uuid.New(), day.Add(time.Hour)); err != nil {
		t.Fatalf("insert second audit row: %v", err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("first run: %v", err)
	}
	at := day.Add(13 * time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, user_id, impersonated, token_name, via, action, object_kind, object_id, object_name, changes, created_at, updated_at)
		VALUES ($1, NULL, false, '', 'admin', 'entries.save', 'entry', 'entry-1', 'Entry', 2, $2, $2)`, auditID, at); err != nil {
		t.Fatalf("restore one archived row: %v", err)
	}
	err := store.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "different rows") {
		t.Fatalf("second run err = %v, want a differing-archive refusal", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want the differing row kept", got)
	}
	if rows := readRows[auditRow](t, archivePath(store, "audit_log", day)); len(rows) != 2 {
		t.Fatalf("archive rows = %d, want the original two rows", len(rows))
	}
}

func TestRowAddedDuringRunStaysInTheTable(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	added := uuid.New()
	store.afterFirstBatch = func() {
		store.afterFirstBatch = nil
		if _, err := pool.Exec(context.Background(), `INSERT INTO audit_log (id, impersonated, token_name, via, action, object_kind, created_at, updated_at)
			VALUES ($1, false, '', 'admin', 'entries.create', 'entry', $2, $2)`, added, day.Add(14*time.Hour)); err != nil {
			t.Errorf("insert during run: %v", err)
		}
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE id = $1)`, added).Scan(&exists); err != nil || !exists {
		t.Fatalf("row added during the run exists = %v, %v; want it kept", exists, err)
	}
	rows := readRows[auditRow](t, archivePath(store, "audit_log", day))
	if len(rows) != 1 {
		t.Fatalf("archive rows = %+v, want only the row visible when the run began", rows)
	}
}

func TestExpiredArchiveFilesAreDeletedWithoutTouchingOtherFiles(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 30)
	insertOldRows(t, ctx, pool, oldDay(now))
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	expiredDay := now.AddDate(0, 0, -30).Truncate(24 * time.Hour)
	expiredDir := filepath.Join(store.dir, "audit_log", "date="+expiredDay.Format("2006-01-02"))
	if err := os.MkdirAll(expiredDir, 0o700); err != nil {
		t.Fatal(err)
	}
	expired := filepath.Join(expiredDir, "part-0.parquet")
	if err := os.WriteFile(expired, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(store.dir, "audit_log", "keep.txt")
	if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second archive run: %v", err)
	}
	if _, err := os.Stat(expired); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired archive stat err = %v, want it deleted", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated file was removed: %v", err)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", oldDay(now))); err != nil {
		t.Fatalf("unexpired archive was removed: %v", err)
	}
}

func TestRunReadsLargeDaysInBatches(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, impersonated, token_name, via, action, object_kind, created_at, updated_at)
		SELECT gen_random_uuid(), false, '', 'admin', 'entries.create', 'entry', $1, $1
		FROM generate_series(1, $2)`, day.Add(time.Hour), batchSize+1); err != nil {
		t.Fatalf("insert a large audit day: %v", err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows = %d, want 0", got)
	}
	rows := readRows[auditRow](t, archivePath(store, "audit_log", day))
	if len(rows) != batchSize+1 {
		t.Fatalf("archive rows = %d, want %d", len(rows), batchSize+1)
	}
	file, err := os.Open(archivePath(store, "audit_log", day))
	if err != nil {
		t.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	parquetFile, err := parquet.OpenFile(file, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if groups := len(parquetFile.Metadata().RowGroups); groups != 2 {
		t.Fatalf("row groups = %d, want 2", groups)
	}
	_ = file.Close()
}

func TestRunArchivesAtMostItsDayBudget(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	older := oldDay(now)
	newer := older.AddDate(0, 0, 1)
	insertOldRows(t, ctx, pool, older)
	insertOldRows(t, ctx, pool, newer)
	store.daysPerRun = 1
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want one day left for the next run", got)
	}
	if got := countRows(t, ctx, pool, "login_history"); got != 2 {
		t.Fatalf("login rows = %d, want both days left after the budget was spent", got)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", older)); err != nil {
		t.Fatalf("oldest day was not archived: %v", err)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", newer)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second day archive stat err = %v, want no file yet", err)
	}
}

func TestRunWithoutTheAdvisoryLockDoesNothing(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		t.Fatalf("take test lock: %v", err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, advisoryLockKey); err != nil {
			t.Errorf("release test lock: %v", err)
		}
	}()
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want the locked run to leave the table alone", got)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", day)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive stat err = %v, want no file from the locked run", err)
	}
}
