package httpapi_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/importer"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	termspkg "gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func newImportApp(t *testing.T, opts ...func(*httpapi.Deps)) (*fiber.App, *pgxpool.Pool, storage.Driver) {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(d.Pool), &river.Config{})
		if err != nil {
			t.Fatalf("river client: %v", err)
		}
		d.Imports = importer.NewStore(d.Pool, jobs, driver)
		for _, opt := range opts {
			opt(d)
		}
	})
	return app, pool, driver
}

func wxrFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../importer/testdata/representative.wxr")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func uploadWXR(t *testing.T, app *fiber.App, token, filename string, content []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/imports/wordpress/wxr", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func runImportScanJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, run importer.Run) error {
	t.Helper()
	w := importer.NewWorker(pool, driver)
	return w.Work(t.Context(), &river.Job[importer.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: importer.MaxAttempts},
		Args:   importer.RunArgs{RunID: run.ID},
	})
}

func runImportExecuteJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, run importer.Run) error {
	t.Helper()
	notify := &testdb.Notifier{}
	w := importer.NewExecuteWorker(pool, driver, auth.NewStore(pool), content.NewStore(pool, notify),
		termspkg.NewStore(pool, notify), menus.NewStore(pool, notify), media.NewStore(pool, driver, notify, nil),
		redirects.NewStore(pool, notify), 10<<20)
	return w.Work(t.Context(), &river.Job[importer.ExecuteArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: importer.MaxAttempts},
		Args:   importer.ExecuteArgs{RunID: run.ID},
	})
}

func TestImportScanUploadLifecycle(t *testing.T) {
	app, pool, driver := newImportApp(t)

	countRows := func(table string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	contentBefore := map[string]int{}
	for _, table := range []string{"entries", "users", "terms", "media", "menus", "menu_items", "redirects"} {
		contentBefore[table] = countRows(table)
	}

	status, body := uploadWXR(t, app, adminToken, "site-export.xml", wxrFixture(t))
	if status != http.StatusAccepted {
		t.Fatalf("upload status = %d body %s, want 202", status, body)
	}
	run := dataOf[importer.Run](t, body)
	if run.ID.String() == "" || run.Status != "queued" {
		t.Fatalf("run = %+v, want a queued run with an id", run)
	}
	for table, want := range contentBefore {
		if got := countRows(table); got != want {
			t.Errorf("%s rows = %d, want unchanged %d after upload", table, got, want)
		}
	}

	// The scan report is served with counts and identifies page builders as
	// unsupported without claiming a conversion.
	if err := runImportScanJob(t, pool, driver, run); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/imports/wordpress/runs/"+run.ID.String(), adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get run status = %d body %s, want 200", status, body)
	}
	done := dataOf[importer.Run](t, body)
	if done.Status != "scanned" || done.Report == nil {
		t.Fatalf("run = %+v, want scanned with a report", done)
	}
	r := done.Report
	if r.Posts != 4 || r.Pages != 3 || r.Categories != 2 || r.Tags != 2 || r.Authors != 2 ||
		r.Media != 1 || r.Menus != 1 || r.Comments != 2 {
		t.Fatalf("report counts = %+v", r)
	}
	if r.UnsupportedPostTypes["portfolio"] != 1 || r.UnsupportedContent != 3 {
		t.Fatalf("unsupported = %v / %d", r.UnsupportedPostTypes, r.UnsupportedContent)
	}
	if len(r.PageBuilders) != 3 || r.Permalinks.Kept != 3 || r.Permalinks.NeedRedirect != 2 {
		t.Fatalf("builders %v permalinks %+v", r.PageBuilders, r.Permalinks)
	}
	if strings.Contains(strings.ToLower(string(body)), "will be converted") {
		t.Fatalf("report must not claim conversion: %s", body)
	}
	for table, want := range contentBefore {
		if got := countRows(table); got != want {
			t.Errorf("%s rows = %d, want unchanged %d after scan", table, got, want)
		}
	}
}

func TestImportUploadRejectsMalformedSafely(t *testing.T) {
	app, _, _ := newImportApp(t)
	status, body := uploadWXR(t, app, adminToken, "broken.xml",
		[]byte(`<?xml version="1.0"?><rss version="2.0"><channel><wp:wxr_version>1.2</wp:wxr_version><item>`))
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("malformed upload status = %d body %s, want 422", status, body)
	}
	lower := strings.ToLower(string(body))
	for _, leak := range []string{"xml syntax", "stack", "sql", "parser", "goroutine"} {
		if strings.Contains(lower, leak) {
			t.Fatalf("error response leaks %q: %s", leak, body)
		}
	}
	if !strings.Contains(string(body), "not a valid WordPress export") {
		t.Fatalf("body %s, want the safe validation message", body)
	}
}

func TestImportUploadRejectsOversized(t *testing.T) {
	app, _, _ := newImportApp(t, func(d *httpapi.Deps) { d.ImportMaxBytes = 1024 })
	status, body := uploadWXR(t, app, adminToken, "big.xml", wxrFixture(t))
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d body %s, want 413", status, body)
	}
	if !strings.Contains(string(body), "file is too large") {
		t.Fatalf("body %s, want the safe too-large message", body)
	}
}

func TestImportStartCreatesOneImportRunPerScan(t *testing.T) {
	app, pool, driver := newImportApp(t)
	status, body := uploadWXR(t, app, adminToken, "site-export.xml", wxrFixture(t))
	if status != http.StatusAccepted {
		t.Fatalf("upload status = %d body %s", status, body)
	}
	scan := dataOf[importer.Run](t, body)
	startURL := "/api/v1/admin/imports/wordpress/runs/" + scan.ID.String() + "/import"
	status, _ = request(t, app, http.MethodPost, startURL, adminToken, "")
	if status != http.StatusConflict {
		t.Fatalf("start before scan status = %d, want 409", status)
	}
	if err := runImportScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	status, body = request(t, app, http.MethodPost, startURL, adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("start status = %d body %s, want 202", status, body)
	}
	run := dataOf[importer.Run](t, body)
	if run.Mode != "import" || run.ScanRunID == nil || *run.ScanRunID != scan.ID || run.Status != "queued" {
		t.Fatalf("import run = %+v, want queued import for scan %s", run, scan.ID)
	}
	status, body = request(t, app, http.MethodPost, startURL, adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("repeat start status = %d body %s, want 202", status, body)
	}
	again := dataOf[importer.Run](t, body)
	if again.ID != run.ID {
		t.Fatalf("repeat start run = %s, want existing import %s", again.ID, run.ID)
	}
	var runs int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("runs = %d, want one scan and one import", runs)
	}
}

func TestImportRetryReturnsSameRun(t *testing.T) {
	app, pool, _ := newImportApp(t)
	status, body := uploadWXR(t, app, adminToken, "site-export.xml", wxrFixture(t))
	if status != http.StatusAccepted {
		t.Fatalf("upload status = %d body %s", status, body)
	}
	run := dataOf[importer.Run](t, body)

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/imports/wordpress/runs/"+run.ID.String()+"/retry", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("retry status = %d body %s, want 202", status, body)
	}
	retried := dataOf[importer.Run](t, body)
	if retried.ID != run.ID {
		t.Fatalf("retry run id = %s, want the same run %s", retried.ID, run.ID)
	}
	var runs int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1: retrying must not create a second run", runs)
	}
}

func TestImportRoutesRequireTheCapability(t *testing.T) {
	app, pool, _ := newImportApp(t)
	editor := roleToken(t, pool, "editor")
	if status, _ := uploadWXR(t, app, editor, "site-export.xml", wxrFixture(t)); status != http.StatusForbidden {
		t.Fatalf("editor upload status = %d, want 403", status)
	}
	if status, _ := uploadWXR(t, app, "", "site-export.xml", wxrFixture(t)); status != http.StatusUnauthorized {
		t.Fatalf("anonymous upload status = %d, want 401", status)
	}
}

// oneAuthorWXR exports one post and its author, who has a usable email address.
const oneAuthorWXR = `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
	<title>Imported Site</title>
	<link>https://wp.example.com</link>
	<wp:wxr_version>1.2</wp:wxr_version>
	<wp:base_site_url>https://wp.example.com</wp:base_site_url>
	<wp:author>
		<wp:author_id>1</wp:author_id>
		<wp:author_login>wxrwriter</wp:author_login>
		<wp:author_email>wxrwriter@example.com</wp:author_email>
		<wp:author_display_name>WXR Writer</wp:author_display_name>
	</wp:author>
	<item>
		<title>Imported Post</title>
		<link>https://wp.example.com/imported-post/</link>
		<dc:creator>wxrwriter</dc:creator>
		<content:encoded><![CDATA[<p>Imported body.</p>]]></content:encoded>
		<excerpt:encoded><![CDATA[]]></excerpt:encoded>
		<wp:post_id>101</wp:post_id>
		<wp:post_date>2024-01-08 10:00:00</wp:post_date>
		<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
		<wp:post_name>imported-post</wp:post_name>
		<wp:status>publish</wp:status>
		<wp:post_type>post</wp:post_type>
	</item>
</channel>
</rss>`

func TestImportStartedWithScopedTokenCreatesNoAccounts(t *testing.T) {
	app, pool, driver := newImportApp(t)
	adminID := testdb.User(t, pool, "administrator")
	token := scopedToken(t, pool, adminID, auth.CapImportsManage)
	status, body := uploadWXR(t, app, token, "site-export.xml", []byte(oneAuthorWXR))
	if status != http.StatusAccepted {
		t.Fatalf("upload status = %d body %s, want 202", status, body)
	}
	scan := dataOf[importer.Run](t, body)
	if err := runImportScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/imports/wordpress/runs/"+scan.ID.String()+"/import", token, "")
	if status != http.StatusAccepted {
		t.Fatalf("start status = %d body %s, want 202", status, body)
	}
	run := dataOf[importer.Run](t, body)
	var storedDecision bool
	if err := pool.QueryRow(t.Context(), `SELECT create_accounts FROM wordpress_import_runs WHERE id = $1`, run.ID).Scan(&storedDecision); err != nil {
		t.Fatalf("read stored account decision: %v", err)
	}
	if storedDecision {
		t.Fatal("import started with a scoped token stored account creation as allowed")
	}
	if err := runImportExecuteJob(t, pool, driver, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}

	var accounts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'wxrwriter@example.com'`).Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if accounts != 0 {
		t.Fatalf("imported author accounts = %d, want 0", accounts)
	}
	var authorID *string
	if err := pool.QueryRow(t.Context(), `SELECT author_id::text FROM entries WHERE slug = 'imported-post'`).Scan(&authorID); err != nil {
		t.Fatalf("read imported entry: %v", err)
	}
	if authorID != nil {
		t.Fatalf("imported entry author = %v, want the existing authorless fallback", *authorID)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/imports/wordpress/runs/"+run.ID.String(), token, "")
	if status != http.StatusOK {
		t.Fatalf("get run status = %d body %s, want 200", status, body)
	}
	done := dataOf[importer.Run](t, body)
	if done.ImportReport == nil || done.ImportReport.UsersCreated != 0 || len(done.ImportReport.AccountFollowUp) != 1 ||
		!strings.Contains(done.ImportReport.AccountFollowUp[0].Reason, "skipped") {
		t.Fatalf("import report = %+v, want no created users and the skipped author reported", done.ImportReport)
	}
}

// scannedAuthorImport uploads and scans oneAuthorWXR and returns the path that
// starts its import.
func scannedAuthorImport(t *testing.T, app *fiber.App, pool *pgxpool.Pool, driver storage.Driver, token string) string {
	t.Helper()
	status, body := uploadWXR(t, app, token, "site-export.xml", []byte(oneAuthorWXR))
	if status != http.StatusAccepted {
		t.Fatalf("upload status = %d body %s, want 202", status, body)
	}
	scan := dataOf[importer.Run](t, body)
	if err := runImportScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	return "/api/v1/admin/imports/wordpress/runs/" + scan.ID.String() + "/import"
}

// checkAuthorAccount fails unless the finished run created the exported
// author's account, or created none and listed the author for follow-up.
func checkAuthorAccount(t *testing.T, app *fiber.App, pool *pgxpool.Pool, runID uuid.UUID, created bool) {
	t.Helper()
	want := 0
	if created {
		want = 1
	}
	var accounts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'wxrwriter@example.com'`).Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if accounts != want {
		t.Errorf("author accounts = %d, want %d", accounts, want)
	}
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/imports/wordpress/runs/"+runID.String(), adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get run status = %d body %s, want 200", status, body)
	}
	report := dataOf[importer.Run](t, body).ImportReport
	if report == nil {
		t.Fatal("finished run has no import report")
	}
	if report.UsersCreated != want || len(report.AccountFollowUp) != 1 ||
		report.AccountFollowUp[0].Email != "wxrwriter@example.com" ||
		strings.Contains(report.AccountFollowUp[0].Reason, "skipped") == created {
		t.Errorf("users created = %d, follow-up = %+v, want %d created and the author listed", report.UsersCreated, report.AccountFollowUp, want)
	}
}

func TestImportStartedAgainWithOtherCredentialKeepsTheDecision(t *testing.T) {
	for _, tc := range []struct {
		name         string
		scopedFirst  bool
		wantAccounts bool
	}{
		{"scoped token, then administrator", true, false},
		{"administrator, then scoped token", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, pool, driver := newImportApp(t)
			first, second := adminToken, scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapImportsManage)
			if tc.scopedFirst {
				first, second = second, first
			}
			startURL := scannedAuthorImport(t, app, pool, driver, first)
			var ids []uuid.UUID
			for _, token := range []string{first, second} {
				status, body := request(t, app, http.MethodPost, startURL, token, "")
				if status != http.StatusAccepted {
					t.Fatalf("start status = %d body %s, want 202", status, body)
				}
				run := dataOf[importer.Run](t, body)
				ids = append(ids, run.ID)
				var stored bool
				if err := pool.QueryRow(t.Context(), `SELECT create_accounts FROM wordpress_import_runs WHERE id = $1`, run.ID).Scan(&stored); err != nil {
					t.Fatal(err)
				}
				if stored != tc.wantAccounts {
					t.Fatalf("start %d: stored decision = %v, want %v", len(ids), stored, tc.wantAccounts)
				}
			}
			if ids[0] != ids[1] {
				t.Fatalf("second start returned run %s, want %s", ids[1], ids[0])
			}
			if err := runImportExecuteJob(t, pool, driver, importer.Run{ID: ids[0]}); err != nil {
				t.Fatalf("execute job: %v", err)
			}
			checkAuthorAccount(t, app, pool, ids[0], tc.wantAccounts)
		})
	}
}

// TestImportFromBeforeAccountDecisionCreatesNoAccountsOnRetry upgrades a
// database holding an unfinished import that has no stored account decision.
func TestImportFromBeforeAccountDecisionCreatesNoAccountsOnRetry(t *testing.T) {
	raw, err := os.ReadFile("../db/migrations/00117_wordpress_import_account_creation.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	up = strings.Replace(up, "-- +goose Up", "", 1)

	app, pool, driver := newImportApp(t)
	token := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapImportsManage)
	status, body := request(t, app, http.MethodPost, scannedAuthorImport(t, app, pool, driver, token), token, "")
	if status != http.StatusAccepted {
		t.Fatalf("start status = %d body %s, want 202", status, body)
	}
	run := dataOf[importer.Run](t, body)
	// t.Context is already cancelled when cleanups run.
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), up); err != nil {
			t.Errorf("restore the column: %v", err)
		}
	})
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'failed' WHERE mode = 'import';
		ALTER TABLE wordpress_import_runs DROP COLUMN create_accounts`); err != nil {
		t.Fatalf("return to the schema without the column: %v", err)
	}
	if _, err := pool.Exec(t.Context(), up); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/imports/wordpress/runs/"+run.ID.String()+"/retry", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("retry status = %d body %s, want 202", status, body)
	}
	if err := runImportExecuteJob(t, pool, driver, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	checkAuthorAccount(t, app, pool, run.ID, false)
}
