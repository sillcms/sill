package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/gutenberg"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	termspkg "gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func unavailableTestMediaFetcher() *mediaFetcher {
	return &mediaFetcher{
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
		client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
		})},
	}
}

func newExecuteWorker(pool *pgxpool.Pool, driver storage.Driver, notify *testdb.Notifier) *ExecuteWorker {
	w := NewExecuteWorker(pool, driver, auth.NewStore(pool), content.NewStore(pool, notify), termspkg.NewStore(pool, notify), menus.NewStore(pool, notify), media.NewStore(pool, driver, notify, nil), redirects.NewStore(pool, notify), 10<<20)
	w.fetcher = unavailableTestMediaFetcher()
	return w
}

func runExecuteJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, notify *testdb.Notifier, run Run) error {
	t.Helper()
	return runExecuteWorker(t, newExecuteWorker(pool, driver, notify), run)
}

func runExecuteWorker(t *testing.T, w *ExecuteWorker, run Run) error {
	t.Helper()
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

func scannedWXRRun(t *testing.T, s *Store, pool *pgxpool.Pool, driver storage.Driver, userID uuid.UUID, wxr string) Run {
	t.Helper()
	scan, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", strings.NewReader(wxr), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	return scan
}

func wxrTestDocument(items ...string) string {
	return `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
	<title>Example Site</title>
	<link>http://wp.example.com</link>
	<wp:wxr_version>1.2</wp:wxr_version>
	<wp:base_site_url>http://wp.example.com</wp:base_site_url>
` + strings.Join(items, "\n") + `
</channel>
</rss>`
}

func wxrTestAttachment(id int, attachmentURL string, meta string) string {
	return fmt.Sprintf(`<item>
	<title>Attachment %d</title>
	<content:encoded><![CDATA[]]></content:encoded>
	<excerpt:encoded><![CDATA[Caption %d]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-04 08:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-04 08:00:00</wp:post_modified_gmt>
	<wp:post_name>attachment-%d</wp:post_name>
	<wp:status>inherit</wp:status>
	<wp:post_type>attachment</wp:post_type>
	<wp:attachment_url>%s</wp:attachment_url>
	%s
</item>`, id, id, id, id, attachmentURL, meta)
}

func wxrTestPost(id int, content, meta string) string {
	return fmt.Sprintf(`<item>
	<title>Post %d</title>
	<content:encoded><![CDATA[%s]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>post-%d</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
	%s
</item>`, id, content, id, id, meta)
}

func wxrTestPage(id int, slug string) string {
	return fmt.Sprintf(`<item>
	<title>Page %d</title>
	<content:encoded><![CDATA[<p>Page %d</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-07 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-07 10:00:00</wp:post_modified_gmt>
	<wp:post_name>%s</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>page</wp:post_type>
</item>`, id, id, id, slug)
}

func wxrTestMenuTerm(id int, slug, name string) string {
	return fmt.Sprintf(`<wp:term>
	<wp:term_id>%d</wp:term_id>
	<wp:term_taxonomy>nav_menu</wp:term_taxonomy>
	<wp:term_slug>%s</wp:term_slug>
	<wp:term_name>%s</wp:term_name>
</wp:term>`, id, slug, name)
}

func wxrTestMenuItem(id int, menuSlug, title string, order, parent int, itemType, object, objectID, itemURL, target string) string {
	meta := wxrMeta("_menu_item_type", itemType) + wxrMeta("_menu_item_menu_item_parent", fmt.Sprint(parent))
	if object != "" {
		meta += wxrMeta("_menu_item_object", object)
	}
	if objectID != "" {
		meta += wxrMeta("_menu_item_object_id", objectID)
	}
	if itemURL != "" {
		meta += wxrMeta("_menu_item_url", itemURL)
	}
	if target != "" {
		meta += wxrMeta("_menu_item_target", target)
	}
	return fmt.Sprintf(`<item>
	<title>%s</title>
	<content:encoded><![CDATA[]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>%d</wp:post_id>
	<wp:post_date>2024-01-09 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-09 10:00:00</wp:post_modified_gmt>
	<wp:post_name>menu-item-%d</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>nav_menu_item</wp:post_type>
	<wp:menu_order>%d</wp:menu_order>
	<category domain="nav_menu" nicename="%s">%s</category>
	%s
</item>`, title, id, id, order, menuSlug, menuSlug, meta)
}

func wxrMeta(key, value string) string {
	return fmt.Sprintf(`<wp:postmeta><wp:meta_key>%s</wp:meta_key><wp:meta_value>%s</wp:meta_value></wp:postmeta>`, key, value)
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 20, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buf.Bytes()
}

type mediaTestNetwork struct {
	fetcher *mediaFetcher
	hits    *atomic.Int32
}

func newMediaTestNetwork(t *testing.T, handler http.HandlerFunc) *mediaTestNetwork {
	t.Helper()
	hits := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "media.example", "public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "private.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "mixed.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, errors.New("no such host")
		}
	}
	dialer := &net.Dialer{}
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}
	return &mediaTestNetwork{fetcher: newMediaFetcherWithNet(lookup, dial), hits: hits}
}

func TestStartImportRequiresScannedRunAndIsIdempotent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	scan, err := s.CreateWXRScan(t.Context(), userID, "site-export.xml", fixture(t), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	if _, err := s.StartImport(t.Context(), userID, scan.ID, true); !errors.Is(err, ErrNotScanned) {
		t.Fatalf("start before scan err = %v, want ErrNotScanned", err)
	}
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if run.Mode != "import" || run.ScanRunID == nil || *run.ScanRunID != scan.ID || run.Status != "queued" {
		t.Fatalf("import run = %+v, want queued import for scan %s", run, scan.ID)
	}
	if _, err := driver.Open(t.Context(), KeyPrefix+"/"+run.ID.String()+".xml"); err != nil {
		t.Fatalf("copied export: %v", err)
	}
	again, err := s.StartImport(t.Context(), userID, scan.ID, true)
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
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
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
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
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
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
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

func TestExecuteWorkerImportsNavigationMenus(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	wxr := wxrTestDocument(
		wxrTestMenuTerm(901, "main-menu", "Main Menu"),
		wxrTestMenuTerm(902, "footer-menu", "Footer Menu"),
		wxrTestPage(201, "about"),
		wxrTestPost(101, `<p>Post target</p>`, ""),
		// The export order is deliberately not menu order.
		wxrTestMenuItem(804, "main-menu", "External Docs", 4, 0, "custom", "", "", "https://example.com/docs?lang=en", "_blank"),
		wxrTestMenuItem(803, "main-menu", "Grandchild Link", 3, 802, "custom", "", "", "https://example.com/inside", ""),
		wxrTestMenuItem(802, "main-menu", "Post Child", 2, 801, "post_type", "post", "101", "", ""),
		wxrTestMenuItem(801, "main-menu", "About Us", 1, 0, "post_type", "page", "201", "", ""),
		wxrTestMenuItem(805, "main-menu", "News Category", 5, 0, "taxonomy", "category", "11", "", ""),
		wxrTestMenuItem(806, "footer-menu", "Footer External", 1, 0, "custom", "", "", "https://example.org/footer", ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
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
		t.Fatalf("run = %q report %+v, want success despite the unsupported taxonomy item", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.MenusCreated != 2 || report.MenuItemsCreated != 5 || len(report.MenuItemErrors) != 1 {
		t.Fatalf("menu report = %+v, want two menus, five items and one item error", report)
	}
	itemErr := report.MenuItemErrors[0]
	if itemErr.SourceID != "805" || itemErr.Menu != "main-menu" || itemErr.Reason != "taxonomy menu items are not supported" {
		t.Fatalf("unsupported menu item error = %+v", itemErr)
	}
	if report.EntriesCreated != 2 {
		t.Fatalf("entries created = %d, want the page and post", report.EntriesCreated)
	}

	var mainMenuID, footerMenuID uuid.UUID
	var mainMenuName, footerMenuName string
	if err := pool.QueryRow(t.Context(), `SELECT id, name FROM menus WHERE location = 'main-menu'`).Scan(&mainMenuID, &mainMenuName); err != nil {
		t.Fatalf("read main menu: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT id, name FROM menus WHERE location = 'footer-menu'`).Scan(&footerMenuID, &footerMenuName); err != nil {
		t.Fatalf("read footer menu: %v", err)
	}
	if mainMenuName != "Main Menu" || footerMenuName != "Footer Menu" {
		t.Fatalf("menu names = %q and %q", mainMenuName, footerMenuName)
	}

	var pageTarget, postTarget uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT target_id FROM wordpress_import_map WHERE kind = 'page' AND source_id = '201'`).Scan(&pageTarget); err != nil {
		t.Fatalf("read page target: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT target_id FROM wordpress_import_map WHERE kind = 'post' AND source_id = '101'`).Scan(&postTarget); err != nil {
		t.Fatalf("read post target: %v", err)
	}
	menuStore := menus.NewStore(pool, notify)
	main, err := menuStore.Get(t.Context(), mainMenuID)
	if err != nil {
		t.Fatalf("get main menu: %v", err)
	}
	if len(main.Items) != 2 || main.Items[0].Label != "About Us" || main.Items[1].Label != "External Docs" {
		t.Fatalf("root items = %+v, want About Us before External Docs", main.Items)
	}
	about := main.Items[0]
	if about.Kind != menus.KindEntry || about.EntryID == nil || *about.EntryID != pageTarget || about.URL != nil {
		t.Fatalf("about item = %+v, want the imported page target %s", about, pageTarget)
	}
	if len(about.Children) != 1 || about.Children[0].Label != "Post Child" {
		t.Fatalf("about children = %+v, want Post Child", about.Children)
	}
	child := about.Children[0]
	if child.Kind != menus.KindEntry || child.EntryID == nil || *child.EntryID != postTarget {
		t.Fatalf("post child = %+v, want the imported post target %s", child, postTarget)
	}
	if len(child.Children) != 1 || child.Children[0].Label != "Grandchild Link" {
		t.Fatalf("post child children = %+v, want Grandchild Link", child.Children)
	}
	grandchild := child.Children[0]
	if grandchild.Kind != menus.KindURL || grandchild.URL == nil || *grandchild.URL != "https://example.com/inside" {
		t.Fatalf("grandchild = %+v, want its external URL", grandchild)
	}
	external := main.Items[1]
	if external.Kind != menus.KindURL || external.URL == nil || *external.URL != "https://example.com/docs?lang=en" || !external.NewTab {
		t.Fatalf("external item = %+v, want label, URL and new-tab flag preserved", external)
	}
	if about.Position != 0 || external.Position != 1 || child.Position != 0 || grandchild.Position != 0 {
		t.Fatalf("positions = about %d external %d child %d grandchild %d", about.Position, external.Position, child.Position, grandchild.Position)
	}

	if n := tableCount(t, pool, "menu_items"); n != 5 {
		t.Fatalf("menu item rows = %d, want 5", n)
	}
	var targetedItems int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map WHERE kind = 'menu_item' AND target_id IS NOT NULL`).Scan(&targetedItems); err != nil {
		t.Fatal(err)
	}
	if targetedItems != 5 {
		t.Fatalf("targeted menu item map rows = %d, want 5", targetedItems)
	}
	var skippedType, skippedReason string
	if err := pool.QueryRow(t.Context(), `SELECT target_type, error FROM wordpress_import_map WHERE kind = 'menu_item' AND source_id = '805'`).Scan(&skippedType, &skippedReason); err != nil {
		t.Fatalf("read unsupported item map row: %v", err)
	}
	if skippedType != "skipped" || skippedReason != itemErr.Reason {
		t.Fatalf("unsupported item map row = %q error %q", skippedType, skippedReason)
	}
	if !slices.Contains(notify.Tags(), "site") {
		t.Fatalf("notifier tags = %v, want the site tag", notify.Tags())
	}
	var pendingSite bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pending_publish_tags WHERE tag = 'site')`).Scan(&pendingSite); err != nil {
		t.Fatal(err)
	}
	if !pendingSite {
		t.Fatal("menu import committed without its deploy notification tag")
	}
}

func TestExecuteWorkerResumeSkipsImportedMenus(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	wxr := wxrTestDocument(
		wxrTestMenuTerm(901, "main-menu", "Main Menu"),
		wxrTestPage(201, "about"),
		wxrTestMenuItem(801, "main-menu", "About Us", 1, 0, "post_type", "page", "201", "", ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if menuCount, itemCount := tableCount(t, pool, "menus"), tableCount(t, pool, "menu_items"); menuCount != 1 || itemCount != 1 {
		t.Fatalf("first import wrote %d menus and %d items, want one each", menuCount, itemCount)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'failed', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatalf("mark run failed for resume: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = 0, state = '{}' WHERE run_id = $1`, run.ID); err != nil {
		t.Fatalf("age checkpoint for resume: %v", err)
	}
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("resumed execute job: %v", err)
	}
	if menuCount, itemCount := tableCount(t, pool, "menus"), tableCount(t, pool, "menu_items"); menuCount != 1 || itemCount != 1 {
		t.Fatalf("resume left %d menus and %d items, want one each", menuCount, itemCount)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get resumed run: %v", err)
	}
	if got.ImportReport == nil || got.ImportReport.MenusSkipped != 1 || got.ImportReport.MenuItemsSkipped != 1 ||
		got.ImportReport.MenusCreated != 0 || got.ImportReport.MenuItemsCreated != 0 {
		t.Fatalf("resumed menu report = %+v, want the existing menu and item skipped", got.ImportReport)
	}
}

type reportMenuError struct {
	SourceID string `json:"source_id"`
	Menu     string `json:"menu"`
	Location string `json:"location"`
	Reason   string `json:"reason"`
}

func importReportMenuErrors(t *testing.T, pool *pgxpool.Pool, runID uuid.UUID) []reportMenuError {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(t.Context(), `SELECT report FROM wordpress_import_runs WHERE id = $1`, runID).Scan(&raw); err != nil {
		t.Fatalf("read import report: %v", err)
	}
	var report struct {
		MenuErrors []reportMenuError `json:"menu_errors"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("decode import report: %v", err)
	}
	return report.MenuErrors
}

func importMapRow(t *testing.T, pool *pgxpool.Pool, kind, sourceID string) (*uuid.UUID, string, string) {
	t.Helper()
	var targetID *uuid.UUID
	var targetType, reason string
	if err := pool.QueryRow(t.Context(), `SELECT target_id, target_type, error FROM wordpress_import_map
		WHERE kind = $1 AND source_id = $2`, kind, sourceID).Scan(&targetID, &targetType, &reason); err != nil {
		t.Fatalf("read %s %s map row: %v", kind, sourceID, err)
	}
	return targetID, targetType, reason
}

func menuSnapshot(t *testing.T, pool *pgxpool.Pool, menuID uuid.UUID) string {
	t.Helper()
	var menuJSON, itemsJSON string
	if err := pool.QueryRow(t.Context(), `SELECT row_to_json(m)::text FROM menus m WHERE id = $1`, menuID).Scan(&menuJSON); err != nil {
		t.Fatalf("snapshot menu row: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(json_agg(row_to_json(i) ORDER BY i.position, i.id)::text, '[]')
		FROM menu_items i WHERE menu_id = $1`, menuID).Scan(&itemsJSON); err != nil {
		t.Fatalf("snapshot menu items: %v", err)
	}
	return menuJSON + "\n" + itemsJSON
}

func TestExecuteWorkerSkipsMenuWhenEditorMenuHasLocation(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	notify := &testdb.Notifier{}
	menuStore := menus.NewStore(pool, notify)
	editorURL := "/editor"
	editorMenu, err := menuStore.Create(t.Context(), "main-menu", "en", menus.Input{
		Name:        "Editor Menu",
		Description: "editor-owned",
		Items: []menus.Item{{
			Label:  "Editor item",
			Kind:   menus.KindURL,
			URL:    &editorURL,
			NewTab: true,
		}},
	})
	if err != nil {
		t.Fatalf("create editor menu: %v", err)
	}
	before := menuSnapshot(t, pool, editorMenu.ID)
	wxr := wxrTestDocument(
		wxrTestMenuTerm(901, "main-menu", "Main Menu"),
		wxrTestMenuItem(801, "main-menu", "Imported item", 1, 0, "custom", "", "", "https://example.com/imported", ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}

	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want success", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.MenusCreated != 0 || report.MenusSkipped != 1 || report.MenuItemsCreated != 0 || report.MenuItemsSkipped != 1 {
		t.Fatalf("menu report = %+v, want the colliding menu and item skipped", report)
	}
	menuErrors := importReportMenuErrors(t, pool, run.ID)
	if len(menuErrors) != 1 {
		t.Fatalf("menu errors = %+v, want one collision", menuErrors)
	}
	if got := menuErrors[0]; got.SourceID != "901" || got.Menu != "main-menu" || got.Location != "main-menu" ||
		got.Reason != "a menu already exists at the location" {
		t.Fatalf("menu error = %+v, want the WordPress menu and colliding location", got)
	}
	if after := menuSnapshot(t, pool, editorMenu.ID); after != before {
		t.Fatalf("editor menu changed\nbefore: %s\nafter:  %s", before, after)
	}
	if menuTarget, targetType, reason := importMapRow(t, pool, "menu", "901"); menuTarget != nil || targetType != "skipped" ||
		reason != "a menu already exists at the location" {
		t.Fatalf("menu map row = target %v type %q error %q, want a skipped decision", menuTarget, targetType, reason)
	}
	if itemTarget, targetType, reason := importMapRow(t, pool, "menu_item", "801"); itemTarget != nil || targetType != "skipped" ||
		reason != "a menu already exists at the location" {
		t.Fatalf("menu item map row = target %v type %q error %q, want a skipped decision", itemTarget, targetType, reason)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'failed', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatalf("mark run failed for resume: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = 0, state = '{}' WHERE run_id = $1`, run.ID); err != nil {
		t.Fatalf("age checkpoint for resume: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, notify, run); err != nil {
		t.Fatalf("resumed execute job: %v", err)
	}
	if after := menuSnapshot(t, pool, editorMenu.ID); after != before {
		t.Fatalf("resume changed the editor menu\nbefore: %s\nafter:  %s", before, after)
	}
	if menuErrors := importReportMenuErrors(t, pool, run.ID); len(menuErrors) != 1 || menuErrors[0].SourceID != "901" {
		t.Fatalf("resumed menu errors = %+v, want the same skipped decision", menuErrors)
	}
	if n := tableCount(t, pool, "menus"); n != 1 {
		t.Fatalf("menus = %d, want only the editor menu", n)
	}
	if n := tableCount(t, pool, "menu_items"); n != 1 {
		t.Fatalf("menu items = %d, want only the editor item", n)
	}
}

func TestExecuteWorkerSkipsSecondMenuWhenLocationsCollide(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	wxr := wxrTestDocument(
		wxrTestMenuTerm(901, "collision-menu", "Collision Menu"),
		wxrTestMenuTerm(902, "collision menu", "Collision Menu Copy"),
		wxrTestMenuItem(801, "collision-menu", "First item", 1, 0, "custom", "", "", "https://example.com/first", ""),
		wxrTestMenuItem(802, "collision menu", "Second item", 1, 0, "custom", "", "", "https://example.com/second", ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}

	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want success", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.MenusCreated != 1 || report.MenusSkipped != 1 || report.MenuItemsCreated != 1 || report.MenuItemsSkipped != 1 {
		t.Fatalf("menu report = %+v, want one menu and item created and one of each skipped", report)
	}
	menuErrors := importReportMenuErrors(t, pool, run.ID)
	if len(menuErrors) != 1 {
		t.Fatalf("menu errors = %+v, want one collision", menuErrors)
	}
	if got := menuErrors[0]; got.SourceID != "902" || got.Menu != "collision menu" || got.Location != "collision-menu" ||
		got.Reason != "a menu already exists at the location" {
		t.Fatalf("menu error = %+v, want the second WordPress menu and normalized location", got)
	}
	var name string
	if err := pool.QueryRow(t.Context(), `SELECT name FROM menus WHERE location = 'collision-menu'`).Scan(&name); err != nil {
		t.Fatalf("read imported menu: %v", err)
	}
	if name != "Collision Menu" {
		t.Fatalf("menu at collision-menu = %q, want the first source menu", name)
	}
	if menuTarget, targetType, _ := importMapRow(t, pool, "menu", "901"); menuTarget == nil || targetType != "menu" {
		t.Fatalf("first menu map row = target %v type %q, want the imported menu", menuTarget, targetType)
	}
	if menuTarget, targetType, reason := importMapRow(t, pool, "menu", "902"); menuTarget != nil || targetType != "skipped" ||
		reason != "a menu already exists at the location" {
		t.Fatalf("second menu map row = target %v type %q error %q, want a skipped decision", menuTarget, targetType, reason)
	}
	if itemTarget, targetType, _ := importMapRow(t, pool, "menu_item", "801"); itemTarget == nil || targetType != "menu_item" {
		t.Fatalf("first item map row = target %v type %q, want the imported item", itemTarget, targetType)
	}
	if itemTarget, targetType, reason := importMapRow(t, pool, "menu_item", "802"); itemTarget != nil || targetType != "skipped" ||
		reason != "a menu already exists at the location" {
		t.Fatalf("second item map row = target %v type %q error %q, want a skipped decision", itemTarget, targetType, reason)
	}
}

func TestResolveImportImageUsesAttachmentIDAndSizedURL(t *testing.T) {
	mediaID := uuid.New()
	refs := &importReferences{
		mediaTargets: map[string]importMediaTarget{
			"301": {id: mediaID, src: "/media/2024/01/cat.png", width: 800, height: 600, mime: "image/png"},
		},
		mediaSourceByURL: map[string]string{
			"http://media.example/uploads/cat.png": "301",
		},
	}
	for _, ref := range []gutenberg.ImageRef{
		{ID: 301, URL: "http://media.example/uploads/cat-300x200.png"},
		{URL: "http://media.example/uploads/cat-300x200.png?ver=2"},
	} {
		got, ok := resolveImportImage(refs, ref)
		if !ok || got.Src != "/media/2024/01/cat.png" || got.Width != 800 || got.Height != 600 {
			t.Errorf("resolveImportImage(%+v) = %+v, %v, want the local cat media", ref, got, ok)
		}
	}
	target := refs.mediaTargets["301"]
	target.mime = "application/pdf"
	refs.mediaTargets["301"] = target
	if got, ok := resolveImportImage(refs, gutenberg.ImageRef{ID: 301}); ok || got.Src != "" {
		t.Errorf("PDF attachment resolved as an image: %+v", got)
	}
	target.mime = "image/avif"
	target.width, target.height = 0, 0
	refs.mediaTargets["301"] = target
	if got, ok := resolveImportImage(refs, gutenberg.ImageRef{ID: 301}); ok || got.Src != "" {
		t.Errorf("dimensionless attachment resolved as an image without dimensions: %+v", got)
	}
	if got, ok := resolveImportImage(refs, gutenberg.ImageRef{ID: 301, Width: 640, Height: 480}); !ok || got.Src == "" {
		t.Errorf("dimensionless attachment with markup dimensions did not resolve: %+v, %v", got, ok)
	}
}

func TestExecuteWorkerImportsMediaAndConnectsContent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	pngBody := testPNG(t, 2, 1)
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBody)
	})
	attachmentURL := "http://media.example/wp-content/uploads/2024/01/cat.png"
	wxr := wxrTestDocument(
		wxrTestPost(101, `<!-- wp:image --><figure class="wp-block-image"><img src="`+attachmentURL+`" alt="Cat inline"/></figure><!-- /wp:image -->`, wxrMeta("_thumbnail_id", "301")),
		wxrTestAttachment(301, attachmentURL, wxrMeta("_wp_attachment_image_alt", "Cat alt")),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	w.fetcher = network.fetcher
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	if hits := network.hits.Load(); hits != 1 {
		t.Fatalf("media downloads = %d, want 1", hits)
	}

	mediaID := wordpressMediaID("http://wp.example.com", "301")
	var storageKey, filename, mime, alt, caption string
	var width, height int
	var uploadedBy *uuid.UUID
	err = pool.QueryRow(t.Context(), `SELECT storage_key, filename, mime, width, height, alt, caption, uploaded_by FROM media WHERE id = $1`, mediaID).
		Scan(&storageKey, &filename, &mime, &width, &height, &alt, &caption, &uploadedBy)
	if err != nil {
		t.Fatalf("read imported media: %v", err)
	}
	if filename != "cat.png" || mime != "image/png" || width != 2 || height != 1 || alt != "Cat alt" || caption != "Caption 301" {
		t.Fatalf("imported media = %q %q %dx%d alt %q caption %q", filename, mime, width, height, alt, caption)
	}
	if uploadedBy == nil || *uploadedBy != userID {
		t.Fatalf("imported media uploader = %v, want the import creator %s", uploadedBy, userID)
	}
	var targetID uuid.UUID
	var targetType, mapError string
	err = pool.QueryRow(t.Context(), `SELECT target_id, target_type, error FROM wordpress_import_map
		WHERE kind = 'media' AND source_id = '301'`).Scan(&targetID, &targetType, &mapError)
	if err != nil {
		t.Fatalf("read media map row: %v", err)
	}
	if targetID != mediaID || targetType != "media" || mapError != "" {
		t.Fatalf("media map row = %s %q error %q, want %s media without an error", targetID, targetType, mapError, mediaID)
	}

	var coverID *uuid.UUID
	var body json.RawMessage
	if err := pool.QueryRow(t.Context(), `SELECT cover_media_id, body FROM entries WHERE slug = 'post-101'`).Scan(&coverID, &body); err != nil {
		t.Fatalf("read imported post: %v", err)
	}
	if coverID == nil || *coverID != mediaID {
		t.Fatalf("cover media = %v, want %s", coverID, mediaID)
	}
	var blocks []struct {
		Type   string `json:"_type"`
		Src    string `json:"src"`
		Alt    string `json:"alt"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := json.Unmarshal(body, &blocks); err != nil {
		t.Fatalf("body is not Portable Text JSON: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Type != "image" || blocks[0].Src != "/media/"+storageKey || blocks[0].Alt != "Cat inline" || blocks[0].Width != 2 || blocks[0].Height != 1 {
		t.Fatalf("body blocks = %+v, want the imported local image with dimensions", blocks)
	}
	var referenceCount int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media_references WHERE media_id = $1`, mediaID).Scan(&referenceCount); err != nil {
		t.Fatal(err)
	}
	if referenceCount != 2 {
		t.Fatalf("media references = %d, want cover and inline references", referenceCount)
	}

	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.ImportReport == nil || got.ImportReport.MediaCreated != 1 || len(got.ImportReport.MediaErrors) != 0 {
		t.Fatalf("import report = %+v, want one created medium and no errors", got.ImportReport)
	}
}

func TestExecuteWorkerRecordsMediaFailuresAndContinues(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing.png":
			http.Error(w, "missing", http.StatusBadGateway)
		case "/large.png":
			_, _ = w.Write(make([]byte, 101))
		default:
			_, _ = w.Write([]byte("<!doctype html><script>alert(1)</script>"))
		}
	})
	wxr := wxrTestDocument(
		wxrTestAttachment(301, "http://127.0.0.1/private.png", ""),
		wxrTestAttachment(302, "http://media.example/missing.png", ""),
		wxrTestAttachment(303, "http://media.example/large.png", ""),
		wxrTestAttachment(304, "http://media.example/page.html", ""),
		wxrTestPost(101, `<p>Text without images.</p>`, ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	w := newExecuteWorker(pool, driver, &testdb.Notifier{})
	w.fetcher = network.fetcher
	w.mediaMaxBytes = 100
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}

	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want success despite per-item media failures", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.EntriesCreated != 1 || report.MediaCreated != 0 || len(report.MediaErrors) != 4 {
		t.Fatalf("report = %+v, want the entry imported and four media errors", report)
	}
	wantReasons := map[string]string{
		"301": "the file host is not public",
		"302": "could not fetch the file",
		"303": "file is too large",
		"304": "unsupported file type",
	}
	for _, item := range report.MediaErrors {
		if want := wantReasons[item.SourceID]; item.Reason != want {
			t.Errorf("media error %s = %q, want %q", item.SourceID, item.Reason, want)
		}
		if strings.Contains(item.Reason, "127.0.0.1") || strings.Contains(item.Reason, "media.example") {
			t.Errorf("media error %s leaks the remote URL: %q", item.SourceID, item.Reason)
		}
	}
	if hits := network.hits.Load(); hits != 3 {
		t.Fatalf("media fetches = %d, want only the three public URLs fetched", hits)
	}
	if n := tableCount(t, pool, "media"); n != 0 {
		t.Fatalf("media rows = %d, want no rows for failed assets", n)
	}
	var failedRows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wordpress_import_map
		WHERE kind = 'media' AND target_type = 'failed' AND error <> ''`).Scan(&failedRows); err != nil {
		t.Fatal(err)
	}
	if failedRows != 4 {
		t.Fatalf("failed media map rows = %d, want 4", failedRows)
	}
}

func TestExecuteWorkerRetriesFailedMediaInLaterImport(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	pngBody := testPNG(t, 1, 1)
	available := &atomic.Bool{}
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		if !available.Load() {
			http.Error(w, "missing", http.StatusBadGateway)
			return
		}
		_, _ = w.Write(pngBody)
	})
	attachmentURL := "http://media.example/cat.png"
	wxr := wxrTestDocument(wxrTestAttachment(301, attachmentURL, ""))
	runImport := func() Run {
		scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
		run, err := s.StartImport(t.Context(), userID, scan.ID, true)
		if err != nil {
			t.Fatalf("StartImport: %v", err)
		}
		w := newExecuteWorker(pool, driver, &testdb.Notifier{})
		w.fetcher = network.fetcher
		if err := runExecuteWorker(t, w, run); err != nil {
			t.Fatalf("execute job: %v", err)
		}
		return run
	}

	first := runImport()
	got, err := s.Get(t.Context(), first.ID)
	if err != nil || got.ImportReport == nil || len(got.ImportReport.MediaErrors) != 1 {
		t.Fatalf("first report = %+v, err %v, want one media error", got.ImportReport, err)
	}
	available.Store(true)
	second := runImport()
	got, err = s.Get(t.Context(), second.ID)
	if err != nil || got.ImportReport == nil || got.ImportReport.MediaCreated != 1 || len(got.ImportReport.MediaErrors) != 0 {
		t.Fatalf("second report = %+v, err %v, want the retry to import the media", got.ImportReport, err)
	}
	if hits := network.hits.Load(); hits != 2 {
		t.Fatalf("media fetches = %d, want the first failure and one retry", hits)
	}
	if n := tableCount(t, pool, "media"); n != 1 {
		t.Fatalf("media rows = %d, want 1", n)
	}
	var targetType, mapError string
	if err := pool.QueryRow(t.Context(), `SELECT target_type, error FROM wordpress_import_map
		WHERE kind = 'media' AND source_id = '301'`).Scan(&targetType, &mapError); err != nil {
		t.Fatal(err)
	}
	if targetType != "media" || mapError != "" {
		t.Fatalf("media map row after retry = %q error %q, want media without an error", targetType, mapError)
	}
}

func TestExecuteWorkerProcessesSkippedAuthorsInLaterImport(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	author := func(id int, login, email string) string {
		return fmt.Sprintf(`<wp:author><wp:author_id>%d</wp:author_id><wp:author_login>%s</wp:author_login>
			<wp:author_email>%s</wp:author_email></wp:author>`, id, login, email)
	}
	wxr := wxrTestDocument(author(1, "writer", "writer@example.com"), author(2, "nomail", ""))
	for _, tc := range []struct {
		name           string
		createAccounts bool
		wantCreated    int
		wantReasons    map[string]string
	}{
		{"accounts not allowed", false, 0, map[string]string{"writer": "skipped", "nomail": "skipped"}},
		{"not allowed again", false, 0, map[string]string{"writer": "skipped", "nomail": "skipped"}},
		{"allowed", true, 1, map[string]string{"writer": "reset the password", "nomail": "no usable email"}},
		{"allowed again", true, 0, map[string]string{"nomail": "no usable email"}},
	} {
		scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
		run, err := s.StartImport(t.Context(), userID, scan.ID, tc.createAccounts)
		if err != nil {
			t.Fatalf("%s: StartImport: %v", tc.name, err)
		}
		if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
			t.Fatalf("%s: execute job: %v", tc.name, err)
		}
		got, err := s.Get(t.Context(), run.ID)
		if err != nil || got.ImportReport == nil {
			t.Fatalf("%s: run = %+v, err %v, want an import report", tc.name, got, err)
		}
		report := got.ImportReport
		if report.UsersCreated != tc.wantCreated {
			t.Errorf("%s: users created = %d, want %d", tc.name, report.UsersCreated, tc.wantCreated)
		}
		if len(report.AccountFollowUp) != len(tc.wantReasons) {
			t.Errorf("%s: follow-up = %+v, want %v", tc.name, report.AccountFollowUp, tc.wantReasons)
		}
		listed := map[string]int{}
		for _, f := range report.AccountFollowUp {
			listed[f.Login]++
			if want := tc.wantReasons[f.Login]; want == "" || !strings.Contains(f.Reason, want) {
				t.Errorf("%s: follow-up for %s = %q, want it to mention %q", tc.name, f.Login, f.Reason, want)
			}
		}
		for login := range tc.wantReasons {
			if listed[login] != 1 {
				t.Errorf("%s: follow-up lists %s %d times, want once", tc.name, login, listed[login])
			}
		}
	}
}

func TestExecuteWorkerLeavesEarlierPostsAuthorlessWhenALaterImportCreatesTheAccount(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	author := `<wp:author><wp:author_id>1</wp:author_id><wp:author_login>writer</wp:author_login>
		<wp:author_email>writer@example.com</wp:author_email></wp:author>`
	creator := `<dc:creator>writer</dc:creator>`
	firstWXR := wxrTestDocument(author, wxrTestPost(101, `<p>First import.</p>`, creator))
	secondWXR := wxrTestDocument(author, wxrTestPost(101, `<p>First import.</p>`, creator), wxrTestPost(102, `<p>Second import.</p>`, creator))

	runImport := func(wxr string, createAccounts bool) {
		t.Helper()
		scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
		run, err := s.StartImport(t.Context(), userID, scan.ID, createAccounts)
		if err != nil {
			t.Fatalf("StartImport: %v", err)
		}
		if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
			t.Fatalf("execute job: %v", err)
		}
	}
	runImport(firstWXR, false)
	runImport(secondWXR, true)

	authors := map[string]string{}
	rows, err := pool.Query(t.Context(), `SELECT e.slug, coalesce(u.email, '') FROM entries e LEFT JOIN users u ON u.id = e.author_id WHERE e.slug IN ('post-101', 'post-102')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var slug, email string
		if err := rows.Scan(&slug, &email); err != nil {
			t.Fatal(err)
		}
		authors[slug] = email
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if author, ok := authors["post-101"]; !ok || author != "" {
		t.Fatalf("post imported before the account exists: found %t with author %q, want found with none", ok, author)
	}
	if authors["post-102"] != "writer@example.com" {
		t.Fatalf("post imported with the account has author %q, want writer@example.com", authors["post-102"])
	}
}

func TestExecuteWorkerDoesNotDownloadCompletedMediaAgain(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	pngBody := testPNG(t, 1, 1)
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pngBody)
	})
	attachmentURL := "http://media.example/cat.png"
	wxr := wxrTestDocument(
		wxrTestAttachment(301, attachmentURL, ""),
		wxrTestPost(101, `<p>Text without images.</p>`, ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	notify := &testdb.Notifier{}
	w := newExecuteWorker(pool, driver, notify)
	w.fetcher = network.fetcher

	item := &wxrItem{fields: map[string]string{
		"post_id":           "301",
		"attachment_url":    attachmentURL,
		"post_modified_gmt": "2024-01-04 08:00:00",
		"title":             "Cat",
	}}
	refs := &importReferences{
		mediaTargets:     map[string]importMediaTarget{},
		mediaSourceByURL: map[string]string{canonicalMediaURL(attachmentURL): "301"},
		startedBy:        &userID,
	}
	prepared, err := w.prepareMediaUnit(t.Context(), "http://wp.example.com", item, refs)
	if err != nil {
		t.Fatalf("prepare media unit: %v", err)
	}
	if prepared.action != mediaUnitCreated {
		t.Fatalf("prepared action = %q, want created", prepared.action)
	}
	if hits := network.hits.Load(); hits != 1 {
		t.Fatalf("downloads after the simulated crashed write = %d, want 1", hits)
	}

	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("execute job after crashed media write: %v", err)
	}
	if hits := network.hits.Load(); hits != 1 {
		t.Fatalf("downloads after import = %d, want the crashed write reused without another download", hits)
	}
	if n := tableCount(t, pool, "media"); n != 1 {
		t.Fatalf("media rows after import = %d, want 1", n)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_runs SET status = 'failed', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatalf("mark run failed for resume: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE wordpress_import_checkpoints SET elements_done = 0, state = '{}' WHERE run_id = $1`, run.ID); err != nil {
		t.Fatalf("age checkpoint for resume: %v", err)
	}
	if err := runExecuteWorker(t, w, run); err != nil {
		t.Fatalf("resumed execute job: %v", err)
	}
	if hits := network.hits.Load(); hits != 1 {
		t.Fatalf("downloads after resume = %d, want no second download", hits)
	}
	if n := tableCount(t, pool, "media"); n != 1 {
		t.Fatalf("media rows after resume = %d, want 1", n)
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

func TestExecuteWorkerRecordsEntryOverBlockLimitAndContinues(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	huge := strings.Repeat("<!-- wp:paragraph --><p>Line</p><!-- /wp:paragraph -->\n", content.MaxBodyBlocks+1)
	wxr := wxrTestDocument(
		wxrTestPost(101, huge, ""),
		wxrTestPost(102, `<p>A normal post.</p>`, ""),
	)
	scan := scannedWXRRun(t, s, pool, driver, userID, wxr)
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want success despite the oversized post", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.EntriesCreated != 1 || len(report.EntryErrors) != 1 {
		t.Fatalf("report = %+v, want one entry created and one entry error", report)
	}
	entryErr := report.EntryErrors[0]
	if entryErr.SourceID != "101" || entryErr.Type != "post" || !strings.Contains(entryErr.Reason, fmt.Sprint(content.MaxBodyBlocks)) {
		t.Fatalf("entry error = %+v, want post 101 refused over the block limit", entryErr)
	}
	if n := tableCount(t, pool, "entries"); n != 1 {
		t.Fatalf("entries = %d, want only the normal post", n)
	}
	if _, targetType, reason := importMapRow(t, pool, "post", "101"); targetType != "failed" || reason != entryErr.Reason {
		t.Fatalf("map row = %q %q, want failed with the block limit reason", targetType, reason)
	}
}

// The scheduler publishes an entry as the user who scheduled it.
func TestExecuteWorkerSchedulesFuturePostsAsTheUserWhoImports(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	post := strings.NewReplacer("2024-01-08 10:00:00</wp:post_date>", "2099-01-08 10:00:00</wp:post_date>",
		"<wp:status>publish<", "<wp:status>future<").Replace(wxrTestPost(101, `<p>Later.</p>`, ""))
	scan := scannedWXRRun(t, s, pool, driver, userID, wxrTestDocument(post))
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	var status string
	var by *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT status, scheduled_by FROM entries`).Scan(&status, &by); err != nil {
		t.Fatal(err)
	}
	if status != "scheduled" || by == nil || *by != userID {
		t.Fatalf("imported post = %q scheduled by %v, want scheduled by %v", status, by, userID)
	}
}

func TestExecuteWorkerRecordsEntryOverByteLimitAndContinues(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	huge := "<!-- wp:paragraph --><p>" + strings.Repeat("word ", content.MaxBodyBytes/5+1) + "</p><!-- /wp:paragraph -->"
	scan := scannedWXRRun(t, s, pool, driver, userID, wxrTestDocument(
		wxrTestPost(101, huge, ""),
		wxrTestPost(102, `<p>A normal post.</p>`, ""),
	))
	run, err := s.StartImport(t.Context(), userID, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	if err := runExecuteJob(t, pool, driver, &testdb.Notifier{}, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import run: %v", err)
	}
	if got.Status != "succeeded" || got.ImportReport == nil {
		t.Fatalf("run = %q report %+v, want success despite the oversized post", got.Status, got.ImportReport)
	}
	report := got.ImportReport
	if report.EntriesCreated != 1 || len(report.EntryErrors) != 1 || report.EntryErrors[0].SourceID != "101" || !strings.Contains(report.EntryErrors[0].Reason, "2 MiB") {
		t.Fatalf("report = %d created, errors %+v, want the normal post created and post 101 refused over 2 MiB", report.EntriesCreated, report.EntryErrors)
	}
}

// A report saved before entry_errors existed decodes with no entry errors and
// encodes without the field, as the OpenAPI spec says, rather than as null.
func TestImportReportWithoutEntryErrorsOmitsTheField(t *testing.T) {
	old := []byte(`{"entries_created":2,"media_errors":[],"menu_errors":[]}`)
	var report ImportReport
	if err := json.Unmarshal(old, &report); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if v, present := fields["entry_errors"]; present {
		t.Errorf("entry_errors = %s, want the field absent", v)
	}
	if string(fields["entries_created"]) != "2" {
		t.Errorf("entries_created = %s, want 2", fields["entries_created"])
	}
}
