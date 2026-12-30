package logarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
	"github.com/riverqueue/river"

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
	if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, user_id, email, success, ip_address, client_key, user_agent, method, provider_key, provider_name, created_at)
		VALUES ($1, NULL, 'person@example.test', true, '192.0.2.10', 'client-secret', 'browser', 'oidc', 'team', 'Team IdP', $2)`, loginID, at); err != nil {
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
	if len(auditRows) != 1 || auditRows[0].ID != auditID.String() || auditRows[0].Action != "entries.save" || auditRows[0].Changes != 2 || !auditRows[0].CreatedAt.Equal(day.Add(13*time.Hour)) {
		t.Fatalf("audit archive rows = %+v", auditRows)
	}
	logins := readRows[loginRow](t, archivePath(store, "login_history", day))
	if len(logins) != 1 || logins[0].ID != loginID.String() || logins[0].Email != "person@example.test" || logins[0].Method != "oidc" || logins[0].ProviderKey != "team" || logins[0].ProviderName != "Team IdP" || logins[0].Success != 1 || !logins[0].CreatedAt.Equal(day.Add(13*time.Hour)) {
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
	// 2026-01-29 is day 20482 after 1970-01-01.
	hits := readRows[hitRow](t, archivePath(store, "redirect_hit_days", day))
	if len(hits) != 1 || hits[0].RedirectID != redirectID.String() || hits[0].Hits != 7 || hits[0].Day != 20482 {
		t.Fatalf("redirect hit archive rows = %+v", hits)
	}
	events := readRows[notFoundRow](t, archivePath(store, "not_found_events", day))
	if len(events) != 1 || events[0].Path != path || events[0].Hits != 3 || events[0].Day != 20482 {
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
	part := archivePath(store, "audit_log", day)
	probe := filepath.Join(filepath.Dir(part), "probe.parquet")
	if err := os.Link(part, probe); err != nil {
		t.Fatalf("link the archived part: %v", err)
	}
	defer func() { _ = os.Remove(probe) }()
	store.afterRename = nil
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows after the second run = %d, want 0", got)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(part), "part-*.parquet"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("archive parts = %v, %v; want only the existing one", matches, err)
	}
	partInfo, err := os.Stat(part)
	if err != nil {
		t.Fatal(err)
	}
	probeInfo, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(partInfo, probeInfo) {
		t.Fatal("second run replaced the archive file whose rows already matched")
	}
	if rows := readRows[auditRow](t, part); len(rows) != 1 {
		t.Fatalf("archive rows = %+v, want the original row", rows)
	}
}

func TestUnwritableDirectoryDeletesNothing(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	insertOldRows(t, ctx, pool, oldDay(now))
	if os.Geteuid() == 0 {
		t.Skip("root can write in any directory")
	}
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

func TestDifferentRowsAreWrittenToTheNextPart(t *testing.T) {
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
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows = %d, want the differing rows archived", got)
	}
	part0 := archivePath(store, "audit_log", day)
	if rows := readRows[auditRow](t, part0); len(rows) != 2 {
		t.Fatalf("part-0 rows = %d, want the original two rows", len(rows))
	}
	part1 := filepath.Join(filepath.Dir(part0), "part-1.parquet")
	rows := readRows[auditRow](t, part1)
	if len(rows) != 1 || rows[0].ID != auditID.String() {
		t.Fatalf("part-1 rows = %+v, want the restored row", rows)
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
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run with a row missing from part-0: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows after the second run = %d, want 0", got)
	}
	part1 := filepath.Join(filepath.Dir(archivePath(store, "audit_log", day)), "part-1.parquet")
	rows = readRows[auditRow](t, part1)
	if len(rows) != 1 || rows[0].ID != added.String() {
		t.Fatalf("part-1 rows = %+v, want the row added during the first run", rows)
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
	writeFileAt(t, expired, now.AddDate(0, 0, -30))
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

func insertAuditRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, action string, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, impersonated, token_name, via, action, object_kind, object_id, object_name, changes, created_at, updated_at)
		VALUES ($1, false, '', 'admin', $2, 'entry', 'entry-1', 'Entry', 1, $3, $3)`, id, action, at); err != nil {
		t.Fatalf("insert audit row %s: %v", id, err)
	}
}

func insertRedirectHit(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, day time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 301)`,
		id, "/hit-"+strings.ReplaceAll(id.String(), "-", "")+"/"); err != nil {
		t.Fatalf("insert redirect %s: %v", id, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirect_hit_days (redirect_id, day, hits) VALUES ($1, $2, 4)`, id, day); err != nil {
		t.Fatalf("insert redirect hit %s: %v", id, err)
	}
}

func TestLowestKeysAreArchived(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	auditZero, auditOther := uuid.Nil, uuid.New()
	loginZero, loginOther := uuid.Nil, uuid.New()
	redirectZero, redirectOther := uuid.Nil, uuid.New()
	at := day.Add(13 * time.Hour)
	insertAuditRow(t, ctx, pool, auditZero, "entries.create", at)
	insertAuditRow(t, ctx, pool, auditOther, "entries.save", at.Add(time.Minute))
	for _, id := range []uuid.UUID{loginZero, loginOther} {
		if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, email, success, method, created_at)
			VALUES ($1, $2, true, 'password', $3)`, id, id.String()+"@example.test", at); err != nil {
			t.Fatalf("insert login row %s: %v", id, err)
		}
	}
	insertRedirectHit(t, ctx, pool, redirectZero, day)
	insertRedirectHit(t, ctx, pool, redirectOther, day)

	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	audits := readRows[auditRow](t, archivePath(store, "audit_log", day))
	if len(audits) != 2 {
		t.Fatalf("audit archive rows = %+v, want the zero UUID and ordinary rows", audits)
	}
	seenAudit := map[string]bool{}
	for _, row := range audits {
		seenAudit[row.ID] = true
	}
	if !seenAudit[auditZero.String()] || !seenAudit[auditOther.String()] {
		t.Fatalf("audit archive ids = %v, want %s and %s", seenAudit, auditZero, auditOther)
	}
	logins := readRows[loginRow](t, archivePath(store, "login_history", day))
	seenLogin := map[string]bool{}
	for _, row := range logins {
		seenLogin[row.ID] = true
	}
	if len(logins) != 2 || !seenLogin[loginZero.String()] || !seenLogin[loginOther.String()] {
		t.Fatalf("login archive rows = %+v, want the zero UUID and ordinary rows", logins)
	}
	hits := readRows[hitRow](t, archivePath(store, "redirect_hit_days", day))
	seenHit := map[string]bool{}
	for _, row := range hits {
		seenHit[row.RedirectID] = true
	}
	if len(hits) != 2 || !seenHit[redirectZero.String()] || !seenHit[redirectOther.String()] {
		t.Fatalf("redirect hit archive rows = %+v, want the zero UUID and ordinary rows", hits)
	}
}

func TestNotFoundPathCannotBeEmpty(t *testing.T) {
	ctx := context.Background()
	_, pool, _ := testStore(t, 0)
	_, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits) VALUES ('', 1)`)
	if err == nil || !strings.Contains(err.Error(), "not_found_log_path_check") {
		t.Fatalf("empty not-found path err = %v, want the path check to reject it", err)
	}
}

func TestFailingTablesDoNotStopOtherTablesOrFileCleanup(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 30)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	for _, table := range []string{"audit_log", "login_history"} {
		if err := os.WriteFile(filepath.Join(store.dir, table), []byte("blocked"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expiredDay := now.AddDate(0, 0, -30).Truncate(24 * time.Hour)
	expiredDir := filepath.Join(store.dir, "redirect_hit_days", "date="+expiredDay.Format("2006-01-02"))
	if err := os.MkdirAll(expiredDir, 0o700); err != nil {
		t.Fatal(err)
	}
	expired := filepath.Join(expiredDir, "part-0.parquet")
	writeFileAt(t, expired, now.AddDate(0, 0, -30))

	err := store.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "audit_log") || !strings.Contains(err.Error(), "login_history") {
		t.Fatalf("archive run err = %v, want both table errors", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want the failed table kept", got)
	}
	if got := countRows(t, ctx, pool, "redirect_hit_days"); got != 0 {
		t.Fatalf("redirect hit rows = %d, want the later table archived despite the failures", got)
	}
	if _, err := os.Stat(archivePath(store, "redirect_hit_days", day)); err != nil {
		t.Fatalf("redirect hit archive was not written: %v", err)
	}
	if _, err := os.Stat(expired); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired archive stat err = %v, want cleanup despite the failures", err)
	}
}

func TestFailingDayDoesNotStopTheNextDay(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	first := oldDay(now).AddDate(0, 0, -1)
	second := oldDay(now)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", first.Add(13*time.Hour))
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", second.Add(13*time.Hour))
	store.afterRename = func() error {
		store.afterRename = nil
		return errors.New("stopped")
	}
	err := store.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("archive run err = %v, want the injected failure", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want only the failed first day left", got)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", second)); err != nil {
		t.Fatalf("second day archive was not written after the first day failed: %v", err)
	}
}

func TestExpiredArchivePartsAreDeletedWithoutTouchingOtherFiles(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	expiredDay := now.AddDate(0, 0, -30).Truncate(24 * time.Hour)
	expiredDir := filepath.Join(store.dir, "audit_log", "date="+expiredDay.Format("2006-01-02"))
	if err := os.MkdirAll(expiredDir, 0o700); err != nil {
		t.Fatal(err)
	}
	parts := []string{}
	for _, name := range []string{"part-0.parquet", "part-1.parquet", "part-2.parquet"} {
		path := filepath.Join(expiredDir, name)
		writeFileAt(t, path, now.AddDate(0, 0, -30))
		parts = append(parts, path)
	}
	other := filepath.Join(expiredDir, "notes.parquet")
	writeFileAt(t, other, now.AddDate(0, 0, -30))
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	for _, path := range parts {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expired part %s stat err = %v, want it deleted", path, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("other file was removed: %v", err)
	}
}

func writeFileAt(t *testing.T, path string, written time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveDaysCountFromWhenTheFileWasWritten(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 30)
	day := now.AddDate(0, 0, -365).Truncate(24 * time.Hour)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	part := archivePath(store, "audit_log", day)
	for _, tc := range []struct {
		age  int
		kept bool
	}{{0, true}, {29, true}, {30, false}} {
		written := now.AddDate(0, 0, -tc.age)
		if err := os.Chtimes(part, written, written); err != nil {
			t.Fatalf("archive of a year-old day after %d days: %v", tc.age, err)
		}
		if err := store.Run(ctx); err != nil {
			t.Fatalf("archive run: %v", err)
		}
		if _, err := os.Stat(part); (err == nil) != tc.kept {
			t.Fatalf("archive written %d days ago stat err = %v, want kept %v", tc.age, err, tc.kept)
		}
	}
}

func TestDamagedPartsDoNotStopTheRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func([]byte) []byte
	}{
		{"empty", func([]byte) []byte { return nil }},
		{"cut off", func(b []byte) []byte { return b[:len(b)/2] }},
		// Its rows still read the same, so only comparing the bytes notices it.
		{"one changed byte in the footer", func(b []byte) []byte {
			i := bytes.LastIndex(b, []byte("parquet-go"))
			b[i] = 'q'
			return b
		}},
		{"overwritten pages", func(b []byte) []byte {
			for i := 4; i < len(b)/3; i++ {
				b[i] = 0xff
			}
			return b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, pool, now := testStore(t, 0)
			day := oldDay(now)
			insertOldRows(t, ctx, pool, day)
			store.afterRename = func() error { return errors.New("stopped") }
			if err := store.Run(ctx); err == nil {
				t.Fatal("first run succeeded, want the injected stop")
			}
			store.afterRename = nil
			part := archivePath(store, "audit_log", day)
			content, err := os.ReadFile(part)
			if err != nil {
				t.Fatal(err)
			}
			damaged := tc.damage(content)
			if err := os.WriteFile(part, damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := store.Run(ctx); err != nil {
				t.Fatalf("run with a damaged part: %v", err)
			}
			for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
				if got := countRows(t, ctx, pool, table); got != 0 {
					t.Errorf("%s rows = %d, want 0", table, got)
				}
			}
			if rows := readRows[auditRow](t, filepath.Join(filepath.Dir(part), "part-1.parquet")); len(rows) != 1 {
				t.Fatalf("next part = %+v, want the row", rows)
			}
			if after, err := os.ReadFile(part); err != nil || !bytes.Equal(after, damaged) {
				t.Fatalf("damaged part was changed (err %v)", err)
			}
		})
	}
}

func TestCreateRootSyncsTheDirectoryAndItsParentOnEveryStart(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "logs")
	for start := 1; start <= 2; start++ {
		for _, failing := range []string{want, base} {
			_, err := createRoot(want, func(path string) error {
				if path == failing {
					return os.ErrPermission
				}
				return nil
			})
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("start %d: createRoot err = %v, want the failed sync of %s", start, err, failing)
			}
		}
	}
	if root, err := createRoot(want, syncDirectory); err != nil || root != want {
		t.Fatalf("createRoot = %q, %v", root, err)
	}
	if _, err := createRoot(filepath.Join(base, "missing", "logs"), syncDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("createRoot below a missing directory err = %v, want a refusal", err)
	}
}

func TestCreateRootRefusesAFileAndLeavesItAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs")
	if err := os.WriteFile(path, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createRoot(path, syncDirectory); err == nil {
		t.Fatal("createRoot accepted a regular file")
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode() != before.Mode() {
		t.Fatalf("file mode = %v, want %v unchanged", after.Mode(), before.Mode())
	}
}

func TestReplacedOrMissingRootKeepsTheRows(t *testing.T) {
	remove := func(t *testing.T, store *Store) {
		if err := os.Rename(store.dir, store.dir+"-unmounted"); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(t *testing.T, store *Store) {
		remove(t, store)
		if err := os.Mkdir(store.dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Store)
		during bool
	}{
		{"missing before the run", remove, false},
		{"replaced before the run", replace, false},
		{"replaced before the delete", replace, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, pool, now := testStore(t, 30)
			insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", oldDay(now).Add(13*time.Hour))
			var otherArchive string
			if tc.during {
				store.afterRename = func() error {
					store.afterRename = nil
					tc.change(t, store)
					otherArchive = filepath.Join(store.dir, "audit_log", "date=2025-01-01", "part-0.parquet")
					if err := os.MkdirAll(filepath.Dir(otherArchive), 0o700); err != nil {
						return err
					}
					writeFileAt(t, otherArchive, now.AddDate(-1, 0, 0))
					return nil
				}
			} else {
				tc.change(t, store)
			}
			if err := store.Run(ctx); err == nil || !strings.Contains(err.Error(), "log archive directory") {
				t.Errorf("archive run err = %v, want the directory refused", err)
			}
			if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
				t.Fatalf("audit rows = %d, want the row kept", got)
			}
			if tc.during {
				if _, err := os.Stat(otherArchive); err != nil {
					t.Fatalf("old file in the replaced directory: %v, want it kept", err)
				}
			}
		})
	}
}

func TestLinkedTableDirectoryIsRefused(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", oldDay(now).Add(13*time.Hour))
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(store.dir, "audit_log")); err != nil {
		t.Fatal(err)
	}
	if err := store.Run(ctx); err == nil {
		t.Fatal("archive run followed a linked table directory")
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want the row kept", got)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("linked directory = %v, err %v, want it empty", entries, err)
	}
}

// A run recognizes rows it already archived by the bytes of the file, so the
// same rows must always give the same bytes, also after other files were
// written with the library's reused buffers.
func TestTheSameRowsGiveTheSameBytes(t *testing.T) {
	id := "user"
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	for _, n := range []int{1, 3, 8, 13, 499, 500, 501, 1203} {
		sameBytes(t, n, func(i int) auditRow {
			row := auditRow{ID: strconv.Itoa(i), Action: "entries.update", Changes: int32(i), CreatedAt: at, UpdatedAt: at}
			if i%3 == 0 {
				row.UserID, row.TokenID = &id, &id
			}
			return row
		}, func(i int) auditRow {
			return auditRow{ID: "other", UserID: &id, Impersonated: 1, DraftID: &id, Changes: -1}
		})
		sameBytes(t, n, func(i int) loginRow {
			return loginRow{ID: strconv.Itoa(i), Email: "a@example.com", Method: "password", CreatedAt: at}
		}, func(i int) loginRow {
			return loginRow{ID: "other", UserID: &id, Success: 1}
		})
		sameBytes(t, n, func(i int) hitRow {
			return hitRow{RedirectID: strconv.Itoa(i), Day: int32(i), Hits: int64(i)}
		}, func(i int) hitRow {
			return hitRow{RedirectID: "other", Hits: -1}
		})
		sameBytes(t, n, func(i int) notFoundRow {
			return notFoundRow{Path: "/" + strconv.Itoa(i), Day: int32(i), Hits: int64(i)}
		}, func(i int) notFoundRow {
			return notFoundRow{Path: "other", Hits: -1}
		})
	}
}

func sameBytes[T any](t *testing.T, n int, row, other func(int) T) {
	t.Helper()
	write := func(n int, row func(int) T) []byte {
		rows := make([]T, n)
		for i := range rows {
			rows[i] = row(i)
		}
		var out bytes.Buffer
		w := newWriter[T](&out)
		if _, err := w.Write(rows); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	want := write(n, row)
	for range 20 {
		write(n+8, other)
		if !bytes.Equal(write(n, row), want) {
			t.Fatalf("%d rows of %T gave two different files", n, *new(T))
		}
	}
}

func TestExpiryIgnoresFilesBehindALink(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	target := t.TempDir()
	old := filepath.Join(target, "date=2025-01-01", "part-0.parquet")
	if err := os.Mkdir(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("elsewhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	written := now.AddDate(-1, 0, 0)
	if err := os.Chtimes(old, written, written); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(store.dir, "audit_log")); err != nil {
		t.Fatal(err)
	}
	if err := store.Run(ctx); err == nil {
		t.Error("archive run accepted a linked table directory")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("file behind the link: %v, want it kept", err)
	}
}

func TestSymlinkedArchiveDirIsCleaned(t *testing.T) {
	ctx := context.Background()
	target, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(testdb.Open(t), link, 0, Retention{
		AuditLog: 24 * time.Hour, LoginHistory: 24 * time.Hour,
		RedirectHits: 24 * time.Hour, NotFoundEvents: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(target, "audit_log", "date=2026-01-02", ".part-0-abc.parquet.tmp")
	if err := os.MkdirAll(filepath.Dir(leftover), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, leftover, time.Now())
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary file stat err = %v, want it removed", err)
	}
}

func TestTemporaryFilesAreRemovedAtRunStart(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 0)
	dir := filepath.Join(store.dir, "audit_log", "date="+oldDay(now).Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	leftovers := []string{}
	for _, name := range []string{".part-0-abc.parquet.tmp", ".part-12-def.parquet.tmp"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("personal data"), 0o600); err != nil {
			t.Fatal(err)
		}
		leftovers = append(leftovers, path)
	}
	other := filepath.Join(dir, "other.tmp")
	copied := filepath.Join(store.dir, "copies", ".part-0-abc.parquet.tmp")
	if err := os.Mkdir(filepath.Dir(copied), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{other, copied} {
		if err := os.WriteFile(path, []byte("not ours"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	for _, path := range leftovers {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary file %s stat err = %v, want it removed", path, err)
		}
	}
	for _, path := range []string{other, copied} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unrelated temporary file was removed: %v", err)
		}
	}
}

func TestRunHasNoDayBudgetAndDoesNotStarveLaterTables(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	first := oldDay(now).AddDate(0, 0, -8)
	for i := range 9 {
		day := first.AddDate(0, 0, i)
		insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	}
	loginDay := oldDay(now)
	if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, email, success, method, created_at)
		VALUES ($1, 'person@example.test', true, 'password', $2)`, uuid.New(), loginDay.Add(13*time.Hour)); err != nil {
		t.Fatalf("insert login row: %v", err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows = %d, want every expired day archived in one run", got)
	}
	if got := countRows(t, ctx, pool, "login_history"); got != 0 {
		t.Fatalf("login rows = %d, want login history not starved by audit days", got)
	}
}

func TestRunWithOnePooledConnectionArchives(t *testing.T) {
	ctx := context.Background()
	_, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	single := testdb.OpenWithParam(t, pool, "pool_max_conns", "1")
	store, err := NewStore(single, filepath.Join(t.TempDir(), "archive"), 0, Retention{
		AuditLog: 24 * time.Hour, LoginHistory: 24 * time.Hour,
		RedirectHits: 24 * time.Hour, NotFoundEvents: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("new archive store: %v", err)
	}
	store.now = func() time.Time { return now }
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := store.Run(runCtx); err != nil {
		t.Fatalf("archive run with one pooled connection: %v", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows = %d, want 0", got)
	}
}

func TestRowsStayWhenTheFileHoldsOtherValues(t *testing.T) {
	// The column holds microseconds, so a nanosecond does not come back.
	type wrongRow struct {
		At time.Time `parquet:"at,timestamp(microsecond:utc)"`
	}
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	deleted := false
	err := archiveOneDay(ctx, store, pool, tableSpec[wrongRow]{
		name: "redirect_hit_days",
		key:  func(wrongRow) rowCursor { return rowCursor{} },
		scanBatch: func(context.Context, pgx.Tx, time.Time, rowCursor, int) ([]wrongRow, error) {
			return []wrongRow{{At: oldDay(now).Add(time.Nanosecond)}}, nil
		},
		deleteDay: func(context.Context, pgx.Tx, time.Time) (int64, error) {
			deleted = true
			return 1, nil
		},
	}, oldDay(now), time.Time{})
	if err == nil || !strings.Contains(err.Error(), "does not hold the rows") {
		t.Errorf("err = %v, want the file refused", err)
	}
	if deleted {
		t.Error("rows were deleted although the file holds other values")
	}
}

func TestReadingBackADamagedFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "damaged.parquet")
	if err := os.WriteFile(path, []byte("not a Parquet file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBack[hitRow](path); err == nil {
		t.Fatal("readBack accepted a damaged file")
	}
}

func archiveLogs(t *testing.T) (lines func() []map[string]any) {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []map[string]any {
		var all []map[string]any
		for dec := json.NewDecoder(&out); dec.More(); {
			var line map[string]any
			if err := dec.Decode(&line); err != nil {
				t.Fatal(err)
			}
			all = append(all, line)
		}
		return all
	}
}

func cleanupWarnings(lines []map[string]any) []map[string]any {
	var warnings []map[string]any
	for _, line := range lines {
		if line["event"] == "log_archive.file_cleanup_cut_short" {
			warnings = append(warnings, line)
		}
	}
	return warnings
}

func TestCutShortFileCleanupLogsOneWarning(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	dir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Cleanup may use half a second of the run, and the files need a second.
	for i := range 100 {
		writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
	}
	store.beforeFile = func() { time.Sleep(10 * time.Millisecond) }
	lines := archiveLogs(t)
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := store.Run(runCtx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	warnings := cleanupWarnings(lines())
	if len(warnings) != 1 {
		t.Fatalf("cleanup warnings = %d, want 1", len(warnings))
	}
	line := warnings[0]
	if line["msg"] != "log archive file cleanup stopped early" {
		t.Errorf("warning message = %q", line["msg"])
	}
	if line["level"] != "WARN" {
		t.Errorf("warning level = %v", line["level"])
	}
	for _, key := range []string{"directories", "files", "removed"} {
		if n, ok := line[key].(float64); !ok || n < 1 {
			t.Errorf("warning attribute %s = %v, want a count", key, line[key])
		}
		delete(line, key)
	}
	for _, key := range []string{"time", "level", "msg", "event"} {
		delete(line, key)
	}
	if len(line) != 0 {
		t.Errorf("warning has more than counts: %v", line)
	}
}

func TestFinishedFileCleanupLogsNoWarning(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	dir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
	}
	lines := archiveLogs(t)
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := store.Run(runCtx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if warnings := cleanupWarnings(lines()); len(warnings) != 0 {
		t.Fatalf("cleanup warnings = %d, want none for a finished cleanup", len(warnings))
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("expired files left = %d, want the cleanup finished", len(files))
	}
}

func TestBatchedFileCleanupStopsAndFinishes(t *testing.T) {
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	setup := func(t *testing.T) (store *Store, dir string, expired int) {
		t.Helper()
		store, err := NewStore(nil, filepath.Join(t.TempDir(), "archive"), 30, Retention{})
		if err != nil {
			t.Fatalf("new archive store: %v", err)
		}
		dir = filepath.Join(store.dir, "audit_log", "date=2025-01-01")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		expired = 3*dirBatchSize + 1
		for i := range expired {
			writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
		}
		writeFileAt(t, filepath.Join(dir, "part-99999.parquet"), now)
		writeFileAt(t, filepath.Join(dir, "notes.parquet"), now.AddDate(-1, 0, 0))
		return store, dir, expired
	}

	t.Run("short share", func(t *testing.T) {
		store, _, _ := setup(t)
		batches := 0
		store.afterDirBatch = func() {
			batches++
			time.Sleep(500 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3200*time.Millisecond)
		cleanup, err := store.deleteExpiredFiles(ctx, now)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if !cleanup.cutShort {
			t.Fatal("cleanup did not say it was cut short")
		}
		if batches != 1 {
			t.Fatalf("cleanup read %d batches, want 1 before stopping", batches)
		}
		if cleanup.files != 0 || cleanup.removed != 0 {
			t.Fatalf("short cleanup reached %d files and removed %d, want none before the listing stopped", cleanup.files, cleanup.removed)
		}
	})

	t.Run("enough time", func(t *testing.T) {
		store, dir, expired := setup(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cleanup, err := store.deleteExpiredFiles(ctx, now)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if cleanup.cutShort {
			t.Fatal("cleanup with enough time said it was cut short")
		}
		if cleanup.removed != expired {
			t.Fatalf("removed %d expired files, want %d", cleanup.removed, expired)
		}
		for _, name := range []string{"part-99999.parquet", "notes.parquet"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Errorf("%s was removed: %v", name, err)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Errorf("files left = %d, want only the unexpired and non-matching files", len(entries))
		}
	})
}

func TestEntryReadErrorsStayShortWhenNoEntryCanBeRead(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("entry detail errors are a Linux and macOS directory stream behavior")
	}
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(nil, filepath.Join(t.TempDir(), "archive"), 30, Retention{})
	if err != nil {
		t.Fatalf("new archive store: %v", err)
	}
	dir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const total = 200
	for i := range total {
		writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	_, probeErr := os.Stat(filepath.Join(dir, "part-0.parquet"))
	if !errors.Is(probeErr, os.ErrPermission) {
		t.Skipf("directory permissions do not make entries unreadable here: %v", probeErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_, err = store.deleteExpiredFiles(ctx, now)
	cancel()
	if err == nil {
		t.Fatal("cleanup err = nil, want entry fstatat errors")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 4 {
		t.Fatalf("cleanup err lines = %d, want 3 entry errors and a count of the rest: %q", len(lines), err)
	}
	for i, line := range lines[:3] {
		if !strings.Contains(line, "fstatat") {
			t.Errorf("kept error %d = %q, want the entry's fstatat error", i, line)
		}
	}
	if lines[3] != "197 more errors reading entries" {
		t.Errorf("error count line = %q, want 197 more errors reading entries", lines[3])
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("errors.Is(cleanup err, os.ErrPermission) = false, err = %v", err)
	}
}

func TestEntryReadErrorSkipsOnlyThatEntry(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("entry detail errors are a Linux and macOS directory stream behavior")
	}
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(nil, filepath.Join(t.TempDir(), "archive"), 30, Retention{})
	if err != nil {
		t.Fatalf("new archive store: %v", err)
	}
	dir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	_, probeErr := os.Stat(filepath.Join(dir, "probe"))
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(probeErr, os.ErrPermission) {
		t.Skipf("directory permissions do not make an entry unreadable here: %v", probeErr)
	}
	total := 2 * dirBatchSize
	for i := range total {
		writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
	}
	batches := 0
	store.afterDirBatch = func() {
		batches++
		mode := os.FileMode(0)
		switch batches {
		case 1:
			mode = 0o400
		case 2:
			mode = 0o700
		}
		if mode != 0 {
			if err := os.Chmod(dir, mode); err != nil {
				t.Errorf("change directory permissions: %v", err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cleanup, err := store.deleteExpiredFiles(ctx, now)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "fstatat") {
		t.Fatalf("cleanup err = %v, want the entry's fstatat error", err)
	}
	if cleanup.files != total-1 || cleanup.removed != total-1 {
		t.Fatalf("cleanup reached %d files and removed %d, want %d of each", cleanup.files, cleanup.removed, total-1)
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 {
		t.Fatalf("files left = %d, want only the unreadable entry", len(left))
	}
}

func TestRootReplacedBeforeExpiryKeepsTheReplacementFiles(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	dayDir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, filepath.Join(dayDir, ".part-0-interrupted.parquet.tmp"), now)
	if err := os.WriteFile(filepath.Join(dayDir, "zz-placeholder"), []byte("scan order"), 0o600); err != nil {
		t.Fatal(err)
	}
	replaced := filepath.Join(dayDir, "part-0.parquet")
	calls := 0
	store.beforeFile = func() {
		calls++
		if calls != 2 {
			return
		}
		if err := os.Rename(store.dir, store.dir+"-old"); err != nil {
			t.Errorf("replace the archive directory: %v", err)
			return
		}
		if err := os.MkdirAll(dayDir, 0o700); err != nil {
			t.Errorf("create the replacement directory: %v", err)
			return
		}
		writeFileAt(t, replaced, now.AddDate(-1, 0, 0))
	}
	err := store.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "log archive directory") {
		t.Errorf("archive run err = %v, want the replaced directory reported", err)
	}
	if _, statErr := os.Stat(replaced); statErr != nil {
		t.Fatalf("replacement archive file: %v, want it kept", statErr)
	}
}

// The directory is replaced after the check, while expired files are deleted.
func TestRootReplacedDuringExpiryKeepsTheReplacementFiles(t *testing.T) {
	store, _, now := testStore(t, 30)
	dayDir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(dayDir, "part-0.parquet")
	writeFileAt(t, part, now.AddDate(-1, 0, 0))
	replaced := false
	store.beforeFile = func() {
		if err := os.Rename(store.dir, store.dir+"-old"); err != nil {
			t.Errorf("replace the archive directory: %v", err)
			return
		}
		replaced = true
		if err := os.MkdirAll(dayDir, 0o700); err != nil {
			t.Errorf("create the replacement directory: %v", err)
			return
		}
		writeFileAt(t, part, now.AddDate(-1, 0, 0))
	}
	if _, err := store.deleteExpiredFiles(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if !replaced {
		t.Fatal("cleanup never reached the expired file")
	}
	oldPart := filepath.Join(store.dir+"-old", "audit_log", "date=2025-01-01", "part-0.parquet")
	if _, err := os.Stat(oldPart); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file in the renamed directory stat err = %v, want it deleted", err)
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("replacement archive file: %v, want it kept", err)
	}
}

func TestSlowFileCleanupLeavesTimeToArchive(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 30)
	insertOldRows(t, ctx, pool, oldDay(now))
	dir := filepath.Join(store.dir, "audit_log", "date=2025-01-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		writeFileAt(t, filepath.Join(dir, "part-"+strconv.Itoa(i)+".parquet"), now.AddDate(-1, 0, 0))
	}
	// Two passes over 40 files would take 8 seconds.
	store.beforeFile = func() { time.Sleep(100 * time.Millisecond) }
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := store.Run(runCtx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	for _, table := range []string{"audit_log", "login_history", "redirect_hit_days", "not_found_events"} {
		if got := countRows(t, ctx, pool, table); got != 0 {
			t.Errorf("%s rows = %d, want them archived", table, got)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 || len(files) == 40 {
		t.Fatalf("expired files left = %d of 40, want some deleted and the rest left for the next run", len(files))
	}
}

func TestCutOffCleanupReachesEveryDirectory(t *testing.T) {
	store, _, now := testStore(t, 30)
	for i := range 40 {
		path := archivePath(store, "audit_log", now.AddDate(0, 0, -i))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFileAt(t, path, now)
	}
	old := archivePath(store, "not_found_events", now)
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, old, now.AddDate(-1, 0, 0))
	store.beforeFile = func() { time.Sleep(10 * time.Millisecond) }
	// One run reaches about 10 of the 41 directories.
	for range 80 {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		_, err := store.deleteExpiredFiles(ctx, now)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
			return
		}
	}
	t.Fatal("80 cleanup runs never reached the expired file in the last directory")
}

func TestDeleteCountMismatchRollsBack(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	insertAuditRow(t, ctx, pool, uuid.New(), "skip-delete", day.Add(14*time.Hour))
	if _, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION logarchive_skip_audit_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.action = 'skip-delete' THEN RETURN NULL; END IF;
			RETURN OLD;
		END; $$`); err != nil {
		t.Fatalf("create trigger function: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TRIGGER logarchive_skip_audit_delete BEFORE DELETE ON audit_log
		FOR EACH ROW EXECUTE FUNCTION logarchive_skip_audit_delete()`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS logarchive_skip_audit_delete ON audit_log`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS logarchive_skip_audit_delete()`)
	})

	err := store.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "deleted 1 rows after writing 2") {
		t.Fatalf("archive run err = %v, want a delete count mismatch", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 2 {
		t.Fatalf("audit rows = %d, want the mismatched delete rolled back", got)
	}
}

func TestArchiveJobUsesItsOwnQueueAndTimeout(t *testing.T) {
	if got := (Args{}).InsertOpts().Queue; got != "log-archive" {
		t.Fatalf("archive queue = %q, want log-archive", got)
	}
	withTimeout, ok := any(NewWorker(nil)).(interface {
		Timeout(*river.Job[Args]) time.Duration
	})
	if !ok {
		t.Fatal("archive worker has no timeout of its own")
	}
	if got := withTimeout.Timeout(nil); got != 30*time.Minute {
		t.Fatalf("archive timeout = %s, want 30m", got)
	}
}

func TestRenamedArchiveSyncsItsDirectoriesBeforeDelete(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	tableDir := filepath.Join(store.dir, "audit_log")
	dateDir := filepath.Join(tableDir, "date="+day.Format("2006-01-02"))
	// A run that stopped right after it created the directories.
	if err := os.MkdirAll(dateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	synced := []string{}
	store.syncDir = func(path string) error {
		synced = append(synced, path)
		return syncDirectory(path)
	}
	checked := false
	store.afterRename = func() error {
		checked = true
		// Fails when the run has already deleted the row and holds its lock.
		if tag, err := pool.Exec(ctx, `SELECT 1 FROM audit_log FOR SHARE NOWAIT`); err != nil || tag.RowsAffected() != 1 {
			t.Errorf("rows were deleted before the directories were synced: %d left, err %v", tag.RowsAffected(), err)
		}
		seenTable, seenDate := false, false
		for _, path := range synced {
			seenTable = seenTable || path == tableDir
			seenDate = seenDate || path == dateDir
		}
		if !seenTable || !seenDate {
			t.Errorf("synced directories before delete = %v, want %s and %s", synced, tableDir, dateDir)
		}
		return nil
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("archive run: %v", err)
	}
	if !checked {
		t.Fatal("the sync order was never checked")
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 0 {
		t.Fatalf("audit rows = %d, want 0", got)
	}
}

func TestADayThatIsTooLargeDoesNotStarveTheOtherTables(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	store, pool, now := testStore(t, 0)
	insertOldRows(t, ctx, pool, oldDay(now))
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (id, impersonated, token_name, via, action, object_kind, created_at, updated_at)
		SELECT gen_random_uuid(), false, '', 'admin', 'entries.create', 'entry', $1, $1
		FROM generate_series(1, $2)`, oldDay(now).Add(time.Hour), batchSize); err != nil {
		t.Fatalf("insert a large audit day: %v", err)
	}
	store.afterFirstBatch = func() {
		store.afterFirstBatch = nil
		time.Sleep(2100 * time.Millisecond)
	}
	if err := store.Run(ctx); err == nil || !strings.Contains(err.Error(), "more than its share") {
		t.Errorf("archive run err = %v, want the large day reported", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != batchSize+1 {
		t.Errorf("audit rows = %d, want all of them kept", got)
	}
	for _, table := range []string{"login_history", "redirect_hit_days", "not_found_events"} {
		if got := countRows(t, ctx, pool, table); got != 0 {
			t.Errorf("%s rows = %d, want them archived", table, got)
		}
	}
}

func TestEveryTableGoesFirstOnceInFourDays(t *testing.T) {
	ctx := context.Background()
	first := map[string]bool{}
	for i := range 4 {
		store, pool, now := testStore(t, 0)
		insertOldRows(t, ctx, pool, oldDay(now))
		store.now = func() time.Time { return now.AddDate(0, 0, i) }
		runCtx, cancel := context.WithCancel(ctx)
		store.afterDay = cancel
		if err := store.Run(runCtx); err == nil {
			t.Fatal("run succeeded, want it stopped after the first day")
		}
		for _, table := range store.tables() {
			if countRows(t, ctx, pool, table.name) == 0 {
				first[table.name] = true
			}
		}
	}
	if len(first) != 4 {
		t.Fatalf("tables archived first = %v, want each of the four", first)
	}
}

func TestSlowQueriesDoNotStarveTheOtherTables(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	insertOldRows(t, ctx, pool, oldDay(now))
	other, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	// As long as the other transaction is open, reading the audit log waits, and
	// so does deleting the login row.
	for _, lock := range []string{`LOCK TABLE audit_log IN ACCESS EXCLUSIVE MODE`, `SELECT 1 FROM login_history FOR UPDATE`} {
		if _, err := other.Exec(ctx, lock); err != nil {
			t.Fatal(err)
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := store.Run(runCtx); err == nil {
		t.Error("run succeeded, want the two slow tables reported")
	}
	if err := other.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"audit_log": 1, "login_history": 1, "redirect_hit_days": 0, "not_found_events": 0} {
		if got := countRows(t, ctx, pool, table); got != want {
			t.Errorf("%s rows = %d, want %d", table, got, want)
		}
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("next run: %v", err)
	}
	for _, table := range []string{"audit_log", "login_history"} {
		if got := countRows(t, ctx, pool, table); got != 0 {
			t.Errorf("%s rows = %d after the next run, want 0", table, got)
		}
		dir := filepath.Dir(archivePath(store, table, oldDay(now)))
		if parts, err := filepath.Glob(filepath.Join(dir, "part-*.parquet")); err != nil || len(parts) != 1 {
			t.Errorf("%s parts = %v, err %v, want the first one used again", table, parts, err)
		}
	}
}

func TestALinkedPartIsNotTheArchive(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	day := oldDay(now)
	insertOldRows(t, ctx, pool, day)
	store.afterRename = func() error { return errors.New("stopped") }
	if err := store.Run(ctx); err == nil {
		t.Fatal("first run succeeded, want the injected stop")
	}
	store.afterRename = nil
	part := archivePath(store, "audit_log", day)
	elsewhere := filepath.Join(t.TempDir(), "moved.parquet")
	if err := os.Rename(part, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, part); err != nil {
		t.Fatal(err)
	}
	if err := store.Run(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if rows := readRows[auditRow](t, filepath.Join(filepath.Dir(part), "part-1.parquet")); len(rows) != 1 {
		t.Fatalf("next part = %+v, want the row", rows)
	}
}

// controlledDeadline ends as though its deadline passed when end is called, so
// a test can stop work at a chosen step instead of waiting for the clock.
// https://github.com/sillcms/sill/issues/1231
type controlledDeadline struct {
	context.Context
	deadline time.Time
	done     chan struct{}
}

func (c *controlledDeadline) Deadline() (time.Time, bool) {
	select {
	case <-c.done:
		return time.Now().Add(-time.Second), true
	default:
		return c.deadline, true
	}
}

func (c *controlledDeadline) Done() <-chan struct{} { return c.done }

func (c *controlledDeadline) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return c.Context.Err()
	}
}

func (c *controlledDeadline) end() { close(c.done) }

func TestDeadlineBetweenDaysIsNotAnError(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 0)
	first := oldDay(now).AddDate(0, 0, -1)
	second := oldDay(now)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", first.Add(13*time.Hour))
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", second.Add(13*time.Hour))
	runCtx := &controlledDeadline{Context: ctx, deadline: time.Now().Add(time.Hour), done: make(chan struct{})}
	ended := false
	store.afterDay = func() {
		if !ended {
			ended = true
			runCtx.end()
		}
	}
	if err := store.Run(runCtx); err != nil {
		t.Fatalf("archive run stopped at its deadline between days: %v", err)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", first)); err != nil {
		t.Fatalf("first day archive: %v", err)
	}
	if _, err := os.Stat(archivePath(store, "audit_log", second)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second day archive stat err = %v, want it left for the next run", err)
	}
	if got := countRows(t, ctx, pool, "audit_log"); got != 1 {
		t.Fatalf("audit rows = %d, want the second day left for the next run", got)
	}
}
