package importer

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func newStore(t *testing.T) (*Store, *pgxpool.Pool, storage.Driver) {
	t.Helper()
	pool := testdb.Open(t)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	return NewStore(pool, jobs, driver), pool, driver
}

func fixture(t *testing.T) io.Reader {
	t.Helper()
	f, err := os.Open("testdata/representative.wxr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func tableCount(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	// The table names are a fixed test-local allow-list, not input.
	allowed := map[string]bool{
		"entries": true, "users": true, "terms": true, "media": true,
		"menus": true, "menu_items": true, "redirects": true,
		"wordpress_import_runs": true, "wordpress_import_map": true,
		"wordpress_import_checkpoints": true, "river_job": true,
	}
	if !allowed[table] {
		t.Fatalf("table %q is not in the test allow-list", table)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func contentTables(t *testing.T, pool *pgxpool.Pool) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range []string{"entries", "users", "terms", "media", "menus", "menu_items", "redirects"} {
		out[table] = tableCount(t, pool, table)
	}
	return out
}

func TestCreateWXRScanWritesNoContent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	before := contentTables(t, pool)

	run, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if run.Status != "queued" || run.Mode != "scan" || run.Source != "wxr" {
		t.Fatalf("run = %+v, want a queued wxr scan", run)
	}
	if run.Filename != "site-export.xml" {
		t.Fatalf("filename = %q", run.Filename)
	}
	if run.SourceRef != "https://wp.example.com" {
		t.Fatalf("source ref = %q, want the export's site URL", run.SourceRef)
	}
	if len(run.SHA256) != 64 {
		t.Fatalf("sha256 = %q", run.SHA256)
	}
	if n := tableCount(t, pool, "river_job"); n != 1 {
		t.Fatalf("river jobs = %d, want 1", n)
	}
	if _, err := driver.Open(t.Context(), KeyPrefix+"/"+run.ID.String()+".xml"); err != nil {
		t.Fatalf("stored upload: %v", err)
	}
	for table, want := range before {
		if got := tableCount(t, pool, table); got != want {
			t.Errorf("%s rows = %d, want unchanged %d", table, got, want)
		}
	}
}

func runScanJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, run Run) error {
	t.Helper()
	w := NewWorker(pool, driver)
	return w.Work(t.Context(), &river.Job[RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: MaxAttempts},
		Args:   RunArgs{RunID: run.ID},
	})
}

func TestWorkerScanCompletesWithReportAndStableIdentities(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	before := contentTables(t, pool)
	run, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}

	if err := runScanJob(t, pool, driver, run); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != "scanned" {
		t.Fatalf("status = %q, want scanned", got.Status)
	}
	if got.Report == nil {
		t.Fatal("scan finished without a report")
	}
	r := got.Report
	if r.Posts != 4 || r.Pages != 3 || r.Categories != 2 || r.Tags != 2 || r.Authors != 2 ||
		r.Media != 1 || r.Menus != 1 || r.Comments != 2 {
		t.Fatalf("report counts = %+v", r)
	}
	if r.UnsupportedPostTypes["portfolio"] != 1 {
		t.Fatalf("unsupported post types = %v", r.UnsupportedPostTypes)
	}
	if r.UnsupportedContent != 3 || len(r.PageBuilders) != 3 {
		t.Fatalf("builders = %v unsupported %d, want 3 builders over 3 objects", r.PageBuilders, r.UnsupportedContent)
	}
	if r.Permalinks.Kept != 3 || r.Permalinks.NeedRedirect != 2 {
		t.Fatalf("permalinks = %+v, want kept 3 redirect 2", r.Permalinks)
	}
	identities := tableCount(t, pool, "wordpress_import_map")
	if identities == 0 {
		t.Fatal("scan recorded no object identities")
	}
	for table, want := range before {
		if got := tableCount(t, pool, table); got != want {
			t.Errorf("%s rows = %d, want unchanged %d after scan", table, got, want)
		}
	}

	// Scanning the same file again must update the same identities, not write
	// new ones: the keys are stable because they come from the file.
	if err := runScanJob(t, pool, driver, run); err != nil {
		t.Fatalf("second scan job: %v", err)
	}
	if got := tableCount(t, pool, "wordpress_import_map"); got != identities {
		t.Fatalf("identities after rescan = %d, want unchanged %d", got, identities)
	}
}

// dieReader fails the body once its budget is spent, the way a crash or a
// lost worker interrupts a scan mid-file.
type dieReader struct {
	r    io.ReadCloser
	left int64
	dead bool
}

func (d *dieReader) Read(p []byte) (int, error) {
	if d.left <= 0 {
		d.dead = true
		return 0, errors.New("read died mid-scan")
	}
	if int64(len(p)) > d.left {
		p = p[:d.left]
	}
	n, err := d.r.Read(p)
	d.left -= int64(n)
	return n, err
}

func (d *dieReader) Close() error { return d.r.Close() }

type dieDriver struct {
	inner  storage.Driver
	at     int64
	broken bool
}

func (d *dieDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	return d.inner.Put(ctx, key, r, size, mime)
}

func (d *dieDriver) Delete(ctx context.Context, key string) error {
	return d.inner.Delete(ctx, key)
}

func (d *dieDriver) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	f, err := d.inner.Open(ctx, key)
	if err != nil || !d.broken {
		return f, err
	}
	return &dieReader{r: f, left: d.at}, nil
}

func TestWorkerScanResumesFromCheckpointAfterInterruption(t *testing.T) {
	s, pool, inner := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	data, err := os.ReadFile("testdata/representative.wxr")
	if err != nil {
		t.Fatal(err)
	}
	driver := &dieDriver{inner: inner, at: int64(len(data) / 2), broken: true}
	run, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}

	w := NewWorker(pool, driver)
	w.checkpointEvery = 1
	job := &river.Job[RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: MaxAttempts},
		Args:   RunArgs{RunID: run.ID},
	}
	if err := w.Work(t.Context(), job); err == nil {
		t.Fatal("interrupted scan must fail so River retries it")
	}
	crashed, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if crashed.Status != "failed" {
		t.Fatalf("status after interruption = %q, want failed", crashed.Status)
	}
	if crashed.Checkpoint == nil || crashed.Checkpoint.OffsetBytes == 0 {
		t.Fatalf("checkpoint after interruption = %+v, want a non-zero offset", crashed.Checkpoint)
	}
	savedOffset := crashed.Checkpoint.OffsetBytes
	identitiesBefore := tableCount(t, pool, "wordpress_import_map")

	// The retry runs the same run row: no second run is created. River
	// retries the job itself; here the storage reads work again.
	driver.broken = false
	runsBefore := tableCount(t, pool, "wordpress_import_runs")
	if err := w.Work(t.Context(), job); err != nil {
		t.Fatalf("resumed scan job: %v", err)
	}
	if got := tableCount(t, pool, "wordpress_import_runs"); got != runsBefore {
		t.Fatalf("runs after retry = %d, want unchanged %d", got, runsBefore)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if done.Status != "scanned" || done.Report == nil {
		t.Fatalf("resumed run = %q report %v", done.Status, done.Report)
	}
	r := done.Report
	if r.Posts != 4 || r.Pages != 3 || r.Media != 1 || r.Comments != 2 || r.UnsupportedContent != 3 {
		t.Fatalf("resumed report = %+v, want the same counts as an uninterrupted scan", r)
	}
	if done.Checkpoint == nil || done.Checkpoint.OffsetBytes < savedOffset {
		t.Fatalf("checkpoint moved backwards: before %d after %+v", savedOffset, done.Checkpoint)
	}
	// Identities the interrupted pass wrote must not duplicate on resume.
	want := map[string]int{}
	rows, err := pool.Query(t.Context(), `SELECT kind, source_id, count(*) FROM wordpress_import_map GROUP BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, sourceID string
		var n int
		if err := rows.Scan(&kind, &sourceID, &n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("identity %s/%s has %d rows, want 1", kind, sourceID, n)
		}
		want[kind]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 || identitiesBefore == 0 {
		t.Fatal("no identities written; the resume assertion would be vacuous")
	}
}

func TestRetryRequeuesSameRunAndRefusesCompleted(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	run, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	retried, err := s.Retry(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if retried.ID != run.ID {
		t.Fatalf("retry returned run %s, want same run %s", retried.ID, run.ID)
	}
	if n := tableCount(t, pool, "wordpress_import_runs"); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
	var jobs int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM river_job WHERE kind = 'wordpress_import_scan' AND args->>'run_id' = $1`,
		run.ID.String()).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 {
		t.Fatalf("scan jobs for run = %d, want 1 (the retry must not duplicate the job)", jobs)
	}

	if err := runScanJob(t, pool, driver, run); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	if _, err := s.Retry(t.Context(), run.ID); !errors.Is(err, ErrComplete) {
		t.Fatalf("retry of a scanned run err = %v, want ErrComplete", err)
	}
	if _, err := s.Retry(t.Context(), [16]byte{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retry of a missing run err = %v, want ErrNotFound", err)
	}
}

func TestCreateWXRScanRejectsMalformedSafely(t *testing.T) {
	s, pool, _ := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	_, err := s.CreateWXRScan(t.Context(), userID, "broken.xml",
		strings.NewReader(`<?xml version="1.0"?><rss version="2.0"><channel><item>`), MaxWXRBytes)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("err = %v, want a ValidationError", err)
	}
	if n := tableCount(t, pool, "wordpress_import_runs"); n != 0 {
		t.Fatalf("runs = %d, want 0 after a rejected upload", n)
	}
	if n := tableCount(t, pool, "river_job"); n != 0 {
		t.Fatalf("river jobs = %d, want 0 after a rejected upload", n)
	}
}
