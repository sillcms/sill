package importer

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func wxrLinkedPost(id int, slug, link string) string {
	return fmt.Sprintf(`<item>
	<title>%s</title>
	<link>%s</link>
	<content:encoded><![CDATA[<p>Post %d</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>%s</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
</item>`, slug, link, id, id, slug)
}

func wxrLinkedPostWithTerms(id int, slug, link string) string {
	return fmt.Sprintf(`<item>
	<title>%s</title>
	<link>%s</link>
	<content:encoded><![CDATA[<p>Post %d</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>%s</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
	<category domain="category" nicename="news">News</category>
	<category domain="post_tag" nicename="featured">Featured</category>
</item>`, slug, link, id, id, slug)
}

func wxrPasswordProtectedObject(id int, typ, slug, link string) string {
	return fmt.Sprintf(`<item>
	<title>%s</title>
	<link>%s</link>
	<content:encoded><![CDATA[<p>Protected %d</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>%s</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>%s</wp:post_type>
	<wp:post_password>secret</wp:post_password>
</item>`, slug, link, id, id, slug, typ)
}

func wxrLinkedPage(id int, slug, link string) string {
	return fmt.Sprintf(`<item>
	<title>%s</title>
	<link>%s</link>
	<content:encoded><![CDATA[<p>Page %d</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-07 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-07 10:00:00</wp:post_modified_gmt>
	<wp:post_name>%s</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>page</wp:post_type>
</item>`, slug, link, id, id, slug)
}

func wxrAuthorDef(id int, login, email string) string {
	return fmt.Sprintf(`<wp:author>
	<wp:author_id>%d</wp:author_id>
	<wp:author_login>%s</wp:author_login>
	<wp:author_email>%s</wp:author_email>
	<wp:author_display_name>%s</wp:author_display_name>
</wp:author>`, id, login, email, login)
}

func wxrCategoryDef(id int, slug, parent string) string {
	return fmt.Sprintf(`<wp:category>
	<wp:term_id>%d</wp:term_id>
	<wp:category_nicename>%s</wp:category_nicename>
	<wp:category_parent>%s</wp:category_parent>
	<wp:cat_name>%s</wp:cat_name>
</wp:category>`, id, slug, parent, slug)
}

func wxrTagDef(id int, slug string) string {
	return fmt.Sprintf(`<wp:tag>
	<wp:term_id>%d</wp:term_id>
	<wp:tag_slug>%s</wp:tag_slug>
	<wp:tag_name>%s</wp:tag_name>
</wp:tag>`, id, slug, slug)
}

func simplePermalinkWXR() string {
	return wxrTestDocument(
		wxrCategoryDef(11, "news", ""),
		wxrCategoryDef(12, "updates", "news"),
		wxrTagDef(21, "release"),
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
		wxrLinkedPage(20, "about", "http://wp.example.com/about/"),
	)
}

func startPermalinkImport(t *testing.T, s *Store, pool *pgxpool.Pool, driver storage.Driver, wxr string) (Run, Run) {
	t.Helper()
	userID := testdb.User(t, pool, "administrator")
	scan, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", strings.NewReader(wxr), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	return scan, run
}

func redirectRows(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT source_path, target FROM redirects ORDER BY source_path`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			t.Fatal(err)
		}
		out[source] = target
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExecuteWorkerCreatesOnlyNeededPermalinkRedirects(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, simplePermalinkWXR())
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Report == nil || len(scanned.Report.Permalinks.Objects) != 5 {
		t.Fatalf("scan permalink objects = %+v, want 5 mappings", scanned.Report)
	}
	if scanned.Report.Permalinks.Kept != 1 || scanned.Report.Permalinks.NeedRedirect != 1 {
		t.Fatalf("scan permalink counts = %+v, want one kept post or page and one needing a redirect", scanned.Report.Permalinks)
	}
	byKey := map[string]PermalinkMapping{}
	for _, m := range scanned.Report.Permalinks.Objects {
		byKey[mappingKey(m)] = m
	}
	if got := byKey["post:10"]; got.SourcePath != "/2024/01/post-10/" || got.DestinationPath != "/blog/post-10/" || got.Outcome != "redirect" {
		t.Fatalf("post scan mapping = %+v", got)
	}
	if got := byKey["page:20"]; got.Outcome != "kept" || got.SourcePath != "/about/" || got.DestinationPath != "/about/" {
		t.Fatalf("page scan mapping = %+v", got)
	}

	var mapRows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map
		WHERE permalink_scan_run_id = $1 AND permalink_outcome <> ''`, scan.ID).Scan(&mapRows); err != nil {
		t.Fatal(err)
	}
	if mapRows != len(scanned.Report.Permalinks.Objects) {
		t.Fatalf("persisted permalink mappings = %d, want scan report parity with %d objects", mapRows, len(scanned.Report.Permalinks.Objects))
	}
	var postSource, postDestination, postOutcome string
	if err := pool.QueryRow(t.Context(), `SELECT source_path, destination_path, permalink_outcome FROM wordpress_import_map
		WHERE permalink_scan_run_id = $1 AND kind = 'post' AND source_id = '10'`, scan.ID).
		Scan(&postSource, &postDestination, &postOutcome); err != nil {
		t.Fatalf("read persisted post mapping: %v", err)
	}
	if postSource != byKey["post:10"].SourcePath || postDestination != byKey["post:10"].DestinationPath || postOutcome != byKey["post:10"].Outcome {
		t.Fatalf("persisted post mapping = %q %q %q, scan report has %+v", postSource, postDestination, postOutcome, byKey["post:10"])
	}

	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || done.ImportReport.RedirectsCreated != 2 || len(done.ImportReport.PermalinkConflicts) != 0 {
		t.Fatalf("import report = %+v, want two redirects and no permalink conflicts", done.ImportReport)
	}
	rows := redirectRows(t, pool)
	want := map[string]string{
		"/2024/01/post-10/":       "/blog/post-10/",
		"/category/news/updates/": "/category/updates/",
	}
	if len(rows) != len(want) {
		t.Fatalf("redirect rows = %+v, want %+v", rows, want)
	}
	for source, target := range want {
		if rows[source] != target {
			t.Fatalf("redirect %s = %q, want %q; all rows %+v", source, rows[source], target, rows)
		}
	}
	if _, exists := rows["/about/"]; exists {
		t.Fatalf("kept page gained a redundant redirect: %+v", rows)
	}
	var unflagged int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM redirects WHERE NOT only_when_missing`).Scan(&unflagged); err != nil {
		t.Fatal(err)
	}
	if unflagged != 0 {
		t.Fatalf("%d imported redirects lack only_when_missing, want every import rule to yield to the live site", unflagged)
	}
}

func TestExecuteWorkerNestedCategoryPermalinkRedirectsToFlatArchive(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrCategoryDef(11, "news", ""),
		wxrCategoryDef(12, "updates", "news"),
	))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/category/news/updates/"] != "/category/updates/" {
		t.Fatalf("redirect rows = %+v, want nested category redirected to its flat archive", rows)
	}
	if _, ok := rows["/category/news/"]; ok {
		t.Fatalf("kept category created a redundant redirect: %+v", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || done.ImportReport.RedirectsCreated != 1 || len(done.ImportReport.PermalinkConflicts) != 0 {
		t.Fatalf("import report = %+v, want one redirect and no conflicts", done.ImportReport)
	}
}

func TestExecuteWorkerAuthorPermalinkRedirectsToBlog(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrAuthorDef(1, "admin", "admin@example.com"),
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/author/admin/"] != "/blog/" {
		t.Fatalf("author redirect missing in %+v", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 0 {
		t.Fatalf("import report = %+v, want no permalink conflicts", done.ImportReport)
	}
}

func TestExecuteWorkerPermalinkRedirectRetryDoesNotDuplicate(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, simplePermalinkWXR())
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("first import: %v", err)
	}
	before := redirectRows(t, pool)
	if len(before) != 2 {
		t.Fatalf("redirects after first import = %+v, want 2", before)
	}

	var done, mappingUnits int
	var rawReport []byte
	if err := pool.QueryRow(t.Context(), `SELECT elements_done, state FROM wordpress_import_checkpoints WHERE run_id = $1`, run.ID).
		Scan(&done, &rawReport); err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map
		WHERE permalink_scan_run_id = $1 AND permalink_outcome <> ''`, scan.ID).Scan(&mappingUnits); err != nil {
		t.Fatal(err)
	}
	var report ImportReport
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("decode checkpoint report: %v", err)
	}
	report.RedirectsCreated = 0
	report.RedirectsSkipped = 0
	report.PermalinkConflicts = nil
	rawReport, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	rewind := done - mappingUnits
	if rewind < 0 {
		t.Fatalf("checkpoint %d cannot rewind %d redirect units", done, mappingUnits)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = $2, state = $3 WHERE run_id = $1`, run.ID, rewind, rawReport); err != nil {
		t.Fatalf("rewind checkpoint: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'queued', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatalf("requeue run: %v", err)
	}
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("replayed redirect phase: %v", err)
	}
	after := redirectRows(t, pool)
	if len(after) != len(before) {
		t.Fatalf("redirect count after replay = %d, want unchanged %d: before %+v after %+v", len(after), len(before), before, after)
	}
	for source, target := range before {
		if after[source] != target {
			t.Fatalf("redirect %s changed from %q to %q", source, target, after[source])
		}
	}
	finished, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get replayed import: %v", err)
	}
	if finished.ImportReport == nil || finished.ImportReport.RedirectsCreated != 0 || finished.ImportReport.RedirectsSkipped != 2 {
		t.Fatalf("replayed redirect report = %+v, want no new redirects and two exact skips", finished.ImportReport)
	}
}

func TestExecuteWorkerUsesTheScanPermalinkSnapshot(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	userID := testdb.User(t, pool, "administrator")
	secondScan, err := s.CreateWXRScan(t.Context(), userID, "changed-export.xml", strings.NewReader(wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2025/02/post-10/"),
	)), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan for changed export: %v", err)
	}
	if err := runScanJob(t, pool, driver, secondScan); err != nil {
		t.Fatalf("second scan job: %v", err)
	}

	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/2024/01/post-10/"] != "/blog/post-10/" {
		t.Fatalf("first scan's redirect missing after a newer scan: %+v", rows)
	}
	if _, exists := rows["/2025/02/post-10/"]; exists {
		t.Fatalf("older import used the newer scan's mapping: %+v", rows)
	}
}

func TestExecuteWorkerInvalidPermalinkPathIsAnActionableConflict(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com//2024/01/post-10/"),
	))
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Report == nil || len(scanned.Report.Permalinks.Objects) != 1 || scanned.Report.Permalinks.Objects[0].Outcome != "unavailable" {
		t.Fatalf("scan permalink report = %+v, want one unavailable mapping", scanned.Report)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none for an unsafe source path", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 {
		t.Fatalf("import report = %+v, want one permalink conflict", done.ImportReport)
	}
	conflict := done.ImportReport.PermalinkConflicts[0]
	if conflict.SourcePath != "//2024/01/post-10/" || !strings.Contains(conflict.Reason, "safe site path") || !strings.Contains(conflict.Reason, "by hand") {
		t.Fatalf("conflict = %+v", conflict)
	}
}

func TestExecuteWorkerPermalinkRedirectEditorCollisionIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	notify := &testdb.Notifier{}
	redirectStore := redirects.NewStore(pool, notify)
	if _, err := redirectStore.Create(t.Context(), redirects.Input{SourcePath: "/2024/01/post-10/", Target: "/manual-choice/", Status: 301}, nil); err != nil {
		t.Fatalf("create editor redirect: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/2024/01/post-10/"] != "/manual-choice/" {
		t.Fatalf("editor redirect was overwritten: %+v", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 {
		t.Fatalf("import report = %+v, want one permalink conflict", done.ImportReport)
	}
	conflict := done.ImportReport.PermalinkConflicts[0]
	if conflict.Kind != "post" || conflict.SourceID != "10" || conflict.SourcePath != "/2024/01/post-10/" || conflict.DestinationPath != "/blog/post-10/" || !strings.Contains(conflict.Reason, "already exists") {
		t.Fatalf("conflict = %+v", conflict)
	}
	var owned int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map WHERE kind = 'redirect'`).Scan(&owned); err != nil {
		t.Fatal(err)
	}
	if owned != 0 {
		t.Fatalf("import claimed %d editor redirect rows", owned)
	}
}

func TestExecuteWorkerPermalinkRedirectLoopIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	notify := &testdb.Notifier{}
	redirectStore := redirects.NewStore(pool, notify)
	if _, err := redirectStore.Create(t.Context(), redirects.Input{SourcePath: "/blog/post-10/", Target: "/2024/01/post-10/", Status: 301}, nil); err != nil {
		t.Fatalf("create reverse redirect: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if len(rows) != 1 || rows["/blog/post-10/"] != "/2024/01/post-10/" {
		t.Fatalf("redirect rows = %+v, want only the editor's reverse rule", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "unsafe") {
		t.Fatalf("import report = %+v, want an actionable loop conflict", done.ImportReport)
	}
}

func TestExecuteWorkerPermalinkPatternCollisionIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	notify := &testdb.Notifier{}
	redirectStore := redirects.NewStore(pool, notify)
	if _, err := redirectStore.Create(t.Context(), redirects.Input{SourcePath: "/2024/*", Target: "/archive/:splat", Status: 301}, nil); err != nil {
		t.Fatalf("create pattern redirect: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if len(rows) != 1 || rows["/2024/*"] != "/archive/:splat" {
		t.Fatalf("redirect rows = %+v, want only the editor pattern", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "pattern") {
		t.Fatalf("import report = %+v, want a pattern conflict", done.ImportReport)
	}
}

func TestExecuteWorkerPermalinkPatternSourceIsAnActionableConflict(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/*"),
	))
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Report == nil || len(scanned.Report.Permalinks.Objects) != 1 ||
		scanned.Report.Permalinks.Objects[0].Outcome != "unavailable" ||
		!strings.Contains(scanned.Report.Permalinks.Objects[0].Reason, "exact redirect") {
		t.Fatalf("scan permalink report = %+v, want one unavailable exact-source mapping", scanned.Report)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none for a pattern-shaped source", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "exact redirect") {
		t.Fatalf("import report = %+v, want an exact-source conflict", done.ImportReport)
	}
}

func TestExecuteWorkerPermalinkLiveEntryCollisionIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'page', 'serving', 'en', $2, 'published', 'Serving', now())`, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("insert live page: %v", err)
	}
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/serving/"),
	))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none shadowing a live entry", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "already served") {
		t.Fatalf("import report = %+v, want a live-entry collision", done.ImportReport)
	}
}

func TestExecuteWorkerPermalinkLocalizedEntryCollisionIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ('zz', 'zz', false)`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "zz") })
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'page', 'serving-zz', 'zz', $2, 'published', 'Serving', now())`, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("insert localized live page: %v", err)
	}
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/zz/serving-zz/"),
	))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none shadowing a localized live entry", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "already served") {
		t.Fatalf("import report = %+v, want a localized live-entry collision", done.ImportReport)
	}
}

func TestExecuteWorkerPlainPermalinkIsAnActionableConflict(t *testing.T) {
	s, pool, driver := newStore(t)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/?p=10"),
	))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none for a query permalink", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 {
		t.Fatalf("import report = %+v, want one permalink conflict", done.ImportReport)
	}
	conflict := done.ImportReport.PermalinkConflicts[0]
	if conflict.Kind != "post" || conflict.SourcePath != "/" || conflict.DestinationPath != "/blog/post-10/" ||
		!strings.Contains(conflict.Reason, "query-based") || !strings.Contains(conflict.Reason, "by hand") {
		t.Fatalf("conflict = %+v", conflict)
	}
}

func TestExecuteWorkerEditedImportRedirectIsNotOverwritten(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/2024/01/post-10/"),
	))
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("first import: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/2024/01/post-10/"] != "/blog/post-10/" {
		t.Fatalf("initial redirects = %+v", rows)
	}
	var redirectID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM redirects WHERE source_path = '/2024/01/post-10/'`).Scan(&redirectID); err != nil {
		t.Fatalf("read redirect id: %v", err)
	}
	if _, err := redirects.NewStore(pool, notify).Update(t.Context(), redirectID, redirects.Input{SourcePath: "/2024/01/post-10/", Target: "/editor-choice/", Status: 301}); err != nil {
		t.Fatalf("editor update: %v", err)
	}
	var onlyWhenMissing bool
	if err := pool.QueryRow(t.Context(), `SELECT only_when_missing FROM redirects WHERE id = $1`, redirectID).Scan(&onlyWhenMissing); err != nil {
		t.Fatal(err)
	}
	if onlyWhenMissing {
		t.Fatal("an editor-changed import redirect still yields to the live site, want the editor's rule to win")
	}

	var done, mappingUnits int
	var rawReport []byte
	if err := pool.QueryRow(t.Context(), `SELECT elements_done, state FROM wordpress_import_checkpoints WHERE run_id = $1`, run.ID).
		Scan(&done, &rawReport); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map
		WHERE permalink_scan_run_id = $1 AND permalink_outcome <> ''`, scan.ID).Scan(&mappingUnits); err != nil {
		t.Fatal(err)
	}
	var report ImportReport
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatal(err)
	}
	report.RedirectsCreated = 0
	report.RedirectsSkipped = 0
	report.PermalinkConflicts = nil
	rawReport, _ = json.Marshal(report)
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = $2, state = $3 WHERE run_id = $1`, run.ID, done-mappingUnits, rawReport); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'queued', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("replayed import: %v", err)
	}
	rows = redirectRows(t, pool)
	if rows["/2024/01/post-10/"] != "/editor-choice/" {
		t.Fatalf("editor-changed redirect was overwritten: %+v", rows)
	}
	finished, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.ImportReport == nil || len(finished.ImportReport.PermalinkConflicts) != 1 ||
		!strings.Contains(finished.ImportReport.PermalinkConflicts[0].Reason, "was changed") {
		t.Fatalf("report = %+v, want an editor-change conflict", finished.ImportReport)
	}
}

func TestExecuteWorkerPermalinkLiveArchiveCollisionIsReported(t *testing.T) {
	s, pool, driver := newStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ('zz', 'zz', false)`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "zz") })
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, post_language_fallback) VALUES (true, 'default')`); err != nil {
		t.Fatalf("enable post language fallback: %v", err)
	}
	parts := []string{
		wxrCategoryDef(11, "news", ""),
		wxrTagDef(21, "featured"),
	}
	for id := 1; id <= redirects.ArchivePageSize+1; id++ {
		slug := fmt.Sprintf("post-%d", id)
		parts = append(parts, wxrLinkedPostWithTerms(id, slug, "http://wp.example.com/blog/"+slug+"/"))
	}
	parts = append(parts,
		wxrLinkedPage(101, "home-collision", "http://wp.example.com/"),
		wxrLinkedPage(102, "blog-archive-collision", "http://wp.example.com/blog/page/2/"),
		wxrLinkedPage(103, "category-archive-collision", "http://wp.example.com/category/news/page/2/"),
		wxrLinkedPage(104, "tag-archive-collision", "http://wp.example.com/tag/featured/page/2/"),
		wxrLinkedPage(105, "missing-archive-page", "http://wp.example.com/blog/page/3/"),
		wxrLinkedPage(106, "localized-archive-collision", "http://wp.example.com/zz/blog/page/2/"),
		wxrLinkedPage(107, "blog-first-page-collision", "http://wp.example.com/blog/page/1/"),
		wxrLinkedPage(108, "category-first-page-collision", "http://wp.example.com/category/news/page/1/"),
		wxrLinkedPage(109, "tag-first-page-collision", "http://wp.example.com/tag/featured/page/1/"),
		wxrLinkedPage(110, "localized-first-page-collision", "http://wp.example.com/zz/blog/page/1/"),
	)
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(parts...))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	liveSources := []string{
		"/", "/blog/page/2/", "/category/news/page/2/", "/tag/featured/page/2/", "/zz/blog/page/2/",
		"/blog/page/1/", "/category/news/page/1/", "/tag/featured/page/1/", "/zz/blog/page/1/",
	}
	for _, source := range liveSources {
		if target, exists := rows[source]; exists {
			t.Fatalf("redirect %s = %q shadows a live public page; all rows %+v", source, target, rows)
		}
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != len(liveSources) {
		t.Fatalf("import report = %+v, want one conflict for each live public page", done.ImportReport)
	}
	conflicts := map[string]bool{}
	for _, conflict := range done.ImportReport.PermalinkConflicts {
		conflicts[conflict.SourcePath] = true
	}
	for _, source := range liveSources {
		if !conflicts[source] {
			t.Fatalf("permalink conflicts = %+v, want source %s", done.ImportReport.PermalinkConflicts, source)
		}
	}
	if rows["/blog/page/3/"] != "/missing-archive-page/" {
		t.Fatalf("redirect rows = %+v, want the page beyond the archive redirected", rows)
	}
}

func TestExecuteWorkerPermalinkSearchCollisionIsReported(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "default language", source: "/search/"},
		{name: "localized search", source: "/zz/search/"},
		{name: "default canonical alias", source: "/search"},
		{name: "localized canonical alias", source: "/zz/search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, driver := newStore(t)
			if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ('zz', 'zz', false)`); err != nil {
				t.Fatalf("insert language: %v", err)
			}
			t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "zz") })
			scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
				wxrLinkedPost(10, "search", "http://wp.example.com"+tc.source),
			))
			scanned, err := s.Get(t.Context(), scan.ID)
			if err != nil {
				t.Fatalf("Get scan: %v", err)
			}
			if scanned.Report == nil || len(scanned.Report.Permalinks.Objects) != 1 {
				t.Fatalf("scan report = %+v, want one post mapping", scanned.Report)
			}
			mapping := scanned.Report.Permalinks.Objects[0]
			if mapping.Outcome != "redirect" || mapping.SourcePath != tc.source || mapping.DestinationPath != "/blog/search/" {
				t.Fatalf("post mapping = %+v, want %s -> /blog/search/", mapping, tc.source)
			}
			if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
				t.Fatalf("execute job: %v", err)
			}
			if target, exists := redirectRows(t, pool)[tc.source]; exists {
				t.Errorf("redirect %s -> %s shadows the public search page", tc.source, target)
			}
			done, err := s.Get(t.Context(), run.ID)
			if err != nil {
				t.Fatalf("Get import: %v", err)
			}
			if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 1 {
				t.Fatalf("import report = %+v, want one search collision", done.ImportReport)
			}
			conflict := done.ImportReport.PermalinkConflicts[0]
			if conflict.SourcePath != tc.source || conflict.DestinationPath != "/blog/search/" || !strings.Contains(conflict.Reason, "already served") {
				t.Fatalf("search conflict = %+v", conflict)
			}
		})
	}
}

func TestExecuteWorkerPermalinkRendererOwnedPathsAreReported(t *testing.T) {
	s, pool, driver := newStore(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ('zz', 'zz', false)`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "zz") })
	sources := []string{"/blog", "/zz/blog", "/rss-en.xml", "/rss-zz.xml", "/sitemap-en.xml", "/sitemap-index.xml", "/robots.txt"}
	items := make([]string, len(sources))
	for i, source := range sources {
		items[i] = wxrLinkedPost(10+i, fmt.Sprintf("owned-%d", i), "http://wp.example.com"+source)
	}
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(items...))
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil {
		t.Fatal("import report is missing")
	}
	reported := map[string]bool{}
	for _, conflict := range done.ImportReport.PermalinkConflicts {
		reported[conflict.SourcePath] = true
	}
	for _, source := range sources {
		if target, exists := rows[source]; exists {
			t.Errorf("redirect %s -> %s shadows a path the renderer owns", source, target)
		}
		if !reported[source] {
			t.Errorf("%s is not listed in permalink_conflicts", source)
		}
	}
}

func TestExecuteWorkerPasswordProtectedPermalinkIsAnUnavailableConflict(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrPasswordProtectedObject(10, "post", "secret-post", "http://wp.example.com/blog/secret-post/"),
		wxrPasswordProtectedObject(20, "page", "secret-page", "http://wp.example.com/secret-page/"),
	))
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Report == nil {
		t.Fatal("scan finished without a report")
	}
	byKey := map[string]PermalinkMapping{}
	for _, mapping := range scanned.Report.Permalinks.Objects {
		byKey[mappingKey(mapping)] = mapping
	}
	for _, key := range []string{"post:10", "page:20"} {
		mapping := byKey[key]
		if mapping.Outcome != "unavailable" || !strings.Contains(mapping.Reason, "imports as a draft") {
			t.Fatalf("scan mapping %s = %+v, want unavailable because it imports as a draft", key, mapping)
		}
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if rows := redirectRows(t, pool); len(rows) != 0 {
		t.Fatalf("redirect rows = %+v, want none for entries imported as drafts", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 2 {
		t.Fatalf("import report = %+v, want conflicts for the protected post and page", done.ImportReport)
	}
	conflicts := map[string]PermalinkConflict{}
	for _, conflict := range done.ImportReport.PermalinkConflicts {
		if !strings.Contains(conflict.Reason, "imports as a draft") {
			t.Fatalf("conflict = %+v, want the draft outcome in its reason", conflict)
		}
		conflicts[conflict.SourcePath] = conflict
	}
	for _, key := range []string{"post:10", "page:20"} {
		mapping := byKey[key]
		conflict, exists := conflicts[mapping.SourcePath]
		if !exists || conflict.Kind != mapping.Kind || conflict.SourceID != mapping.SourceID || conflict.DestinationPath != mapping.DestinationPath {
			t.Fatalf("scan mapping = %+v, import conflicts = %+v; want the same object and paths", mapping, done.ImportReport.PermalinkConflicts)
		}
	}
}

func TestExecuteWorkerAttachmentPermalinkRedirectsToParent(t *testing.T) {
	s, pool, driver := newStore(t)
	attachment := `<item>
	<title>Image</title>
	<link>http://wp.example.com/2024/01/parent-post/image/</link>
	<content:encoded><![CDATA[]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>30</wp:post_id>
	<wp:post_date>2024-01-09 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-09 10:00:00</wp:post_modified_gmt>
	<wp:post_name>image</wp:post_name>
	<wp:status>inherit</wp:status>
	<wp:post_parent>10</wp:post_parent>
	<wp:post_type>attachment</wp:post_type>
	<wp:attachment_url>http://media.example/wp-content/uploads/image.png</wp:attachment_url>
</item>`
	_, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "parent-post", "http://wp.example.com/2024/01/parent-post/"),
		attachment,
	))
	pngBody := testPNG(t, 1, 1)
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wp-content/uploads/image.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBody)
	})
	notify := &testdb.Notifier{}
	worker := newExecuteWorker(pool, driver, notify)
	worker.fetcher = network.fetcher
	if err := runExecuteWorker(t, worker, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	rows := redirectRows(t, pool)
	if rows["/2024/01/parent-post/image/"] != "/blog/parent-post/" {
		t.Fatalf("attachment redirect missing in %+v", rows)
	}
	if rows["/2024/01/parent-post/"] != "/blog/parent-post/" {
		t.Fatalf("parent post redirect missing in %+v", rows)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.ImportReport == nil || len(done.ImportReport.PermalinkConflicts) != 0 {
		t.Fatalf("import report = %+v, want no permalink conflicts", done.ImportReport)
	}
}

func TestScanWithEscapedNulPermalinkFinishesAndImportReportsIt(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, wxrTestDocument(
		wxrLinkedPost(10, "post-10", "http://wp.example.com/nul%00/"),
	))
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Status != "scanned" || len(scanned.Report.Permalinks.Objects) != 1 || scanned.Report.Permalinks.Objects[0].Outcome != "unavailable" {
		t.Fatalf("scan = %s %+v, want a finished scan with one unavailable mapping", scanned.Status, scanned.Report)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if len(done.ImportReport.PermalinkConflicts) != 1 || !strings.Contains(done.ImportReport.PermalinkConflicts[0].Reason, "escaped character") {
		t.Fatalf("import report = %+v, want the escaped permalink as a conflict", done.ImportReport)
	}
}

func TestSubfolderSiteNoticeReachesScanAndImportReports(t *testing.T) {
	s, pool, driver := newStore(t)
	wxr := strings.Replace(wxrTestDocument(wxrAuthorDef(5, "alice", "alice@example.com")),
		"<wp:base_site_url>http://wp.example.com</wp:base_site_url>", "<wp:base_site_url>http://wp.example.com/news</wp:base_site_url>", 1)
	scan, run := startPermalinkImport(t, s, pool, driver, wxr)
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if notices := scanned.Report.Permalinks.Notices; len(notices) != 1 || !strings.Contains(notices[0], "/news/") {
		t.Fatalf("scan notices = %q, want one naming the folder", notices)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if notices := done.ImportReport.PermalinkNotices; len(notices) != 1 || !strings.Contains(notices[0], "by hand") {
		t.Fatalf("import notices = %q, want the scan's notice", notices)
	}
}

func TestImportFromPreUpgradeScanAsksForRescan(t *testing.T) {
	s, pool, driver := newStore(t)
	scan, run := startPermalinkImport(t, s, pool, driver, simplePermalinkWXR())
	// A scan finished before this upgrade has counts but no objects or notices.
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs
		SET report = report #- '{permalinks,objects}' #- '{permalinks,notices}' WHERE id = $1`, scan.ID); err != nil {
		t.Fatal(err)
	}
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if raw, _ := json.Marshal(scanned.Report.Permalinks); !strings.Contains(string(raw), `"objects":[]`) || !strings.Contains(string(raw), `"notices":[]`) {
		t.Fatalf("historical scan permalinks = %s, want empty arrays", raw)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	done, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if notices := done.ImportReport.PermalinkNotices; len(notices) != 1 || !strings.Contains(notices[0], "scan the export again") {
		t.Fatalf("import notices = %q, want a rescan notice", notices)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs
		SET report = report #- '{permalink_conflicts}' #- '{permalink_notices}' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	historical, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get historical import: %v", err)
	}
	if raw, _ := json.Marshal(historical.ImportReport); !strings.Contains(string(raw), `"permalink_conflicts":[]`) || !strings.Contains(string(raw), `"permalink_notices":[]`) {
		t.Fatalf("historical import report = %s, want empty arrays", raw)
	}
}
