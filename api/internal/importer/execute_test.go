package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/storage"
	termspkg "gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func newExecuteWorker(pool *pgxpool.Pool, driver storage.Driver, notify *testdb.Notifier) *ExecuteWorker {
	return NewExecuteWorker(pool, driver, auth.NewStore(pool), content.NewStore(pool, notify), termspkg.NewStore(pool, notify))
}

func runExecuteJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, notify *testdb.Notifier, run Run) error {
	t.Helper()
	w := newExecuteWorker(pool, driver, notify)
	return w.Work(t.Context(), &river.Job[ExecuteArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: MaxAttempts},
		Args:   ExecuteArgs{RunID: run.ID},
	})
}

func scannedFixtureRun(t *testing.T, s *Store, pool *pgxpool.Pool, driver storage.Driver, userID uuid.UUID) Run {
	t.Helper()
	scan, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	return scan
}

func TestStartImportRequiresScannedRunAndIsIdempotent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	scan, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if _, err := s.StartImport(t.Context(), userID, scan.ID); !errors.Is(err, ErrNotScanned) {
		t.Fatalf("start before scan err = %v, want ErrNotScanned", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	run, err := s.StartImport(t.Context(), userID, scan.ID)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if run.Mode != "import" || run.ScanRunID == nil || *run.ScanRunID != scan.ID || run.Status != "queued" {
		t.Fatalf("import run = %+v, want queued import for scan %s", run, scan.ID)
	}
	if _, err := driver.Open(t.Context(), KeyPrefix+"/"+run.ID.String()+".xml"); err != nil {
		t.Fatalf("copied export: %v", err)
	}
	again, err := s.StartImport(t.Context(), userID, scan.ID)
	if err != nil {
		t.Fatalf("second StartImport: %v", err)
	}
	if again.ID != run.ID {
		t.Fatalf("second start run = %s, want existing import %s", again.ID, run.ID)
	}
	var jobs int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM river_job WHERE kind = 'wordpress_import_execute' AND args->>'run_id' = $1`,
		run.ID.String()).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 {
		t.Fatalf("execute jobs = %d, want 1", jobs)
	}
}

func TestExecuteWorkerImportsCoreContent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	scan := scannedFixtureRun(t, s, pool, driver, userID)
	run, err := s.StartImport(t.Context(), userID, scan.ID)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	notify := &testdb.Notifier{}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want succeeded with an import report", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.UsersCreated != 2 || report.TermsCreated != 4 || report.EntriesCreated != 7 {
		t.Fatalf("report = %+v, want 2 users, 4 terms and 7 entries created", report)
	}
	if report.EntriesSkipped != 0 {
		t.Fatalf("entries skipped = %d, want 0 on a clean import", report.EntriesSkipped)
	}
	if len(report.AccountFollowUp) != 2 || report.AccountFollowUp[0].Email != "admin@example.com" || report.AccountFollowUp[1].Email != "jane@example.com" {
		t.Fatalf("account follow-up = %+v, want both new authors listed for password resets", report.AccountFollowUp)
	}

	var entryID uuid.UUID
	var status, title, authorEmail string
	var publishedAt, createdAt, updatedAt time.Time
	var body json.RawMessage
	err = pool.QueryRow(t.Context(), `SELECT e.id, e.status, e.title, e.published_at, e.created_at, e.updated_at,
		u.email, e.body
		FROM entries e JOIN users u ON u.id = e.author_id WHERE e.type = 'post' AND e.slug = 'hello-world'`).
		Scan(&entryID, &status, &title, &publishedAt, &createdAt, &updatedAt, &authorEmail, &body)
	if err != nil {
		t.Fatalf("read hello-world: %v", err)
	}
	if status != "published" || title != "Hello World" || authorEmail != "admin@example.com" {
		t.Fatalf("hello-world status/title/author = %q %q %q", status, title, authorEmail)
	}
	wantDate := time.Date(2024, 1, 8, 10, 0, 0, 0, time.UTC)
	if !publishedAt.Equal(wantDate) || !createdAt.Equal(wantDate) || !updatedAt.Equal(wantDate) {
		t.Fatalf("hello-world dates = published %s created %s updated %s, want %s", publishedAt, createdAt, updatedAt, wantDate)
	}
	if bytes.Contains(body, []byte("<!-- wp:")) || bytes.Contains(body, []byte("/wp:")) {
		t.Fatalf("body retains WordPress block comments: %s", body)
	}
	var blocks []struct {
		Type  string `json:"_type"`
		Style string `json:"style"`
	}
	if err := json.Unmarshal(body, &blocks); err != nil {
		t.Fatalf("body is not Portable Text JSON: %v", err)
	}
	if len(blocks) != 2 || blocks[0].Type != "block" || blocks[0].Style != "h2" || blocks[1].Style != "normal" {
		t.Fatalf("body blocks = %+v, want converted heading and paragraph", blocks)
	}

	var draftStatus string
	var draftPublished *time.Time
	var draftAuthor *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT status, published_at, author_id FROM entries WHERE slug = 'draft-notes'`).
		Scan(&draftStatus, &draftPublished, &draftAuthor); err != nil {
		t.Fatalf("read draft-notes: %v", err)
	}
	if draftStatus != "draft" || draftPublished != nil || draftAuthor == nil {
		t.Fatalf("draft-notes = status %q published %v author %v", draftStatus, draftPublished, draftAuthor)
	}
	var protectedStatus string
	var protectedPublished *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT status, published_at FROM entries WHERE slug = 'protected-post'`).
		Scan(&protectedStatus, &protectedPublished); err != nil {
		t.Fatalf("read protected-post: %v", err)
	}
	if protectedStatus != "draft" || protectedPublished != nil {
		t.Fatalf("protected-post = status %q published %v, want an unpublished draft", protectedStatus, protectedPublished)
	}
	var landingStatus string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM entries WHERE type = 'page' AND slug = 'landing'`).Scan(&landingStatus); err != nil {
		t.Fatalf("read landing page: %v", err)
	}
	if landingStatus != "draft" {
		t.Fatalf("landing page status = %q, want draft", landingStatus)
	}

	termsForHello := map[string]string{}
	rows, err := pool.Query(t.Context(), `SELECT tm.taxonomy, tm.slug FROM entry_terms et
		JOIN terms tm ON tm.id = et.term_id WHERE et.entry_id = $1`, entryID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var taxonomy, slug string
		if err := rows.Scan(&taxonomy, &slug); err != nil {
			t.Fatal(err)
		}
		termsForHello[taxonomy] = slug
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if termsForHello["category"] != "news" || termsForHello["tag"] != "release" {
		t.Fatalf("hello-world terms = %v, want news category and release tag", termsForHello)
	}
	var parentSlug string
	if err := pool.QueryRow(t.Context(), `SELECT p.slug FROM terms c JOIN terms p ON p.id = c.parent_id WHERE c.slug = 'updates'`).
		Scan(&parentSlug); err != nil {
		t.Fatalf("read updates parent: %v", err)
	}
	if parentSlug != "news" {
		t.Fatalf("updates parent = %q, want news", parentSlug)
	}

	var adminHash, janeHash *string
	if err := pool.QueryRow(t.Context(), `SELECT password_hash FROM users WHERE email = 'admin@example.com'`).Scan(&adminHash); err != nil {
		t.Fatalf("read admin hash: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT password_hash FROM users WHERE email = 'jane@example.com'`).Scan(&janeHash); err != nil {
		t.Fatalf("read jane hash: %v", err)
	}
	if adminHash != nil || janeHash != nil {
		t.Fatalf("imported password hashes = admin %v jane %v, want neither", adminHash, janeHash)
	}
	var janeRole string
	if err := pool.QueryRow(t.Context(), `SELECT role FROM users WHERE email = 'jane@example.com'`).Scan(&janeRole); err != nil {
		t.Fatalf("read jane role: %v", err)
	}
	if janeRole != "contributor" {
		t.Fatalf("jane role = %q, want contributor", janeRole)
	}

	var pending bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pending_publish_tags WHERE tag = $1)`, "entry:"+entryID.String()).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if !pending {
		t.Fatal("published import committed without its deploy notification tag")
	}
	if len(notify.Calls()) == 0 {
		t.Fatal("notifier was never called inside an import transaction")
	}
	var termRows, targetedTermRows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*), count(target_id) FROM wordpress_import_map WHERE kind = 'term'`).
		Scan(&termRows, &targetedTermRows); err != nil {
		t.Fatal(err)
	}
	if termRows != 4 || targetedTermRows != 4 {
		t.Fatalf("term map rows/targets = %d/%d, want the scan's 4 category and tag rows targeted in place", termRows, targetedTermRows)
	}
}

func TestExecuteWorkerIgnoresWXRAuthorPasswordAndRole(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	wxr := `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
	<title>Imported Site</title>
	<link>https://wp.example.com</link>
	<wp:wxr_version>1.2</wp:wxr_version>
	<wp:base_site_url>https://wp.example.com</wp:base_site_url>
	<wp:author>
		<wp:author_id>1</wp:author_id>
		<wp:author_login>claimed-admin</wp:author_login>
		<wp:author_email>claimed-admin@example.com</wp:author_email>
		<wp:author_display_name>Claimed Admin</wp:author_display_name>
		<wp:author_password_hash>$P$B12345678abcdefghijklmnopqrstuv</wp:author_password_hash>
		<wp:author_role>administrator</wp:author_role>
	</wp:author>
</channel>
</rss>`
	scan, err := s.CreateWXRScan(t.Context(), userID, "authors.xml", strings.NewReader(wxr), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	run, err := s.StartImport(t.Context(), userID, scan.ID)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}

	var role string
	var hash *string
	if err := pool.QueryRow(t.Context(), `SELECT role, password_hash FROM users WHERE email = 'claimed-admin@example.com'`).
		Scan(&role, &hash); err != nil {
		t.Fatalf("read imported author: %v", err)
	}
	if role != "contributor" {
		t.Fatalf("imported author role = %q, want contributor", role)
	}
	if hash != nil {
		t.Fatalf("imported author password hash = %v, want none", *hash)
	}

	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.ImportReport == nil || len(got.ImportReport.AccountFollowUp) != 1 ||
		got.ImportReport.AccountFollowUp[0].Email != "claimed-admin@example.com" {
		t.Fatalf("account follow-up = %+v, want the imported author listed for a password reset", got.ImportReport)
	}
}

func TestExecuteWorkerRetrySkipsImportedObjectsWithoutDuplicatingThem(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	scan := scannedFixtureRun(t, s, pool, driver, userID)
	run, err := s.StartImport(t.Context(), userID, scan.ID)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE OR REPLACE FUNCTION fail_dated_post_terms() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN
			IF EXISTS (SELECT 1 FROM terms WHERE id = NEW.term_id AND slug IN ('updates', 'featured')) THEN
				RAISE EXCEPTION 'test term write failure';
			END IF;
			RETURN NEW;
		END $fn$`); err != nil {
		t.Fatalf("create test trigger function: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE TRIGGER fail_dated_post_terms BEFORE INSERT ON entry_terms
		FOR EACH ROW EXECUTE FUNCTION fail_dated_post_terms()`); err != nil {
		t.Fatalf("create test trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_dated_post_terms ON entry_terms`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS fail_dated_post_terms()`)
	})
	notify := &testdb.Notifier{}
	job := &river.Job[ExecuteArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: MaxAttempts},
		Args:   ExecuteArgs{RunID: run.ID},
	}
	w := newExecuteWorker(pool, driver, notify)
	if err := w.Work(t.Context(), job); err == nil {
		t.Fatal("first import must fail on the test term write failure")
	}
	failed, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get failed run: %v", err)
	}
	if failed.Status != "failed" || failed.Checkpoint == nil || failed.Checkpoint.ElementsDone == 0 {
		t.Fatalf("failed run = %q checkpoint %+v", failed.Status, failed.Checkpoint)
	}
	var helloCount int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = 'hello-world'`).Scan(&helloCount); err != nil {
		t.Fatal(err)
	}
	if helloCount != 1 {
		t.Fatalf("hello-world rows after partial failure = %d, want 1 committed object", helloCount)
	}
	var datedExists bool
	var entryTags int
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM entries WHERE slug = 'dated-post'),
		(SELECT count(*) FROM pending_publish_tags WHERE tag LIKE 'entry:%')`).Scan(&datedExists, &entryTags); err != nil {
		t.Fatal(err)
	}
	if datedExists || entryTags != 1 {
		t.Fatalf("failed entry rollback left dated-post present %v and entry deploy tags %d, want none and only hello-world's tag", datedExists, entryTags)
	}
	if _, err := pool.Exec(t.Context(), `DROP TRIGGER fail_dated_post_terms ON entry_terms`); err != nil {
		t.Fatalf("drop test trigger: %v", err)
	}

	// Make the checkpoint older than the map. The retry must use the map to
	// skip post 101 rather than insert it again.
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = 0 WHERE run_id = $1`, run.ID); err != nil {
		t.Fatalf("age checkpoint: %v", err)
	}
	if err := w.Work(t.Context(), job); err != nil {
		t.Fatalf("retried import: %v", err)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get retried run: %v", err)
	}
	if done.Status != "succeeded" || done.ImportReport == nil {
		t.Fatalf("retried run = %q report %+v", done.Status, done.ImportReport)
	}
	report := done.ImportReport
	if report.EntriesCreated != 7 || report.EntriesSkipped != 1 {
		t.Fatalf("entry report = %+v, want 7 created and the already imported first entry skipped", report)
	}
	for _, slug := range []string{"hello-world", "dated-post", "draft-notes", "protected-post", "about", "home", "landing"} {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = $1`, slug).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("entries with slug %s = %d, want exactly 1 after retry", slug, n)
		}
	}
	for _, email := range []string{"admin@example.com", "jane@example.com"} {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("users with email %s = %d, want exactly 1 after retry", email, n)
		}
	}
	for _, slug := range []string{"news", "updates", "release", "featured"} {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM terms WHERE slug = $1`, slug).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("terms with slug %s = %d, want exactly 1 after retry", slug, n)
		}
	}
	var targets int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map
		WHERE kind IN ('post', 'page') AND target_id IS NOT NULL`).Scan(&targets); err != nil {
		t.Fatal(err)
	}
	if targets != 7 {
		t.Fatalf("post/page map targets = %d, want 7", targets)
	}

	// Relationships must survive a resumed run: the post after the checkpoint
	// still needs the author and terms committed before the interruption.
	var datedAuthor string
	if err := pool.QueryRow(t.Context(), `SELECT u.email FROM entries e JOIN users u ON u.id = e.author_id
		WHERE e.slug = 'dated-post'`).Scan(&datedAuthor); err != nil {
		t.Fatalf("read dated-post author: %v", err)
	}
	if datedAuthor != "jane@example.com" {
		t.Fatalf("dated-post author = %q, want jane@example.com", datedAuthor)
	}
	var termCount int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_terms et
		JOIN entries e ON e.id = et.entry_id WHERE e.slug = 'dated-post'`).Scan(&termCount); err != nil {
		t.Fatal(err)
	}
	if termCount != 2 {
		t.Fatalf("dated-post term count = %d, want category and tag", termCount)
	}
	if done.Error != "" {
		t.Fatalf("successful retry kept an error: %q", done.Error)
	}
}

func TestExecuteWorkerRejectsUnexpectedRun(t *testing.T) {
	_, pool, driver := newStore(t)
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	missing := uuid.New()
	err := w.Work(context.Background(), &river.Job[ExecuteArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: MaxAttempts},
		Args:   ExecuteArgs{RunID: missing},
	})
	if err != nil {
		t.Fatalf("missing run job err = %v, want nil so River does not retry forever", err)
	}
}
