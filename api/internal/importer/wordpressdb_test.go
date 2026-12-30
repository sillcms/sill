package importer

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"reflect"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/logging"
	"gocms/api/internal/testdb"
)

func TestWordPressTableNamesValidation(t *testing.T) {
	for _, prefix := range []string{"wp_", "wp2_", "a", "WP_Site_9"} {
		if _, err := wordpressTableNames(prefix); err != nil {
			t.Errorf("prefix %q: %v, want accepted", prefix, err)
		}
	}
	for _, prefix := range []string{"", "wp-;", "wp`;DROP", "wp x", "wp.x", "x\"y", "wp*`", "é"} {
		if _, err := wordpressTableNames(prefix); err == nil {
			t.Errorf("prefix %q accepted, want rejected before it reaches SQL", prefix)
		}
	}
}

func TestSnapshotWordPressDatabaseValidatesInputBeforeConnecting(t *testing.T) {
	dsn := logging.Secret("user:pass@tcp(127.0.0.1:1)/wordpress")
	if _, err := SnapshotWordPressDatabase(t.Context(), dsn, "bad`prefix"); err == nil ||
		!strings.Contains(err.Error(), "table prefix") {
		t.Fatalf("bad prefix err = %v, want a table prefix validation error", err)
	}
	if _, err := SnapshotWordPressDatabase(t.Context(), "", "wp_"); err == nil ||
		!strings.Contains(err.Error(), "WORDPRESS_DATABASE_URL") {
		t.Fatalf("empty dsn err = %v, want a WORDPRESS_DATABASE_URL validation error", err)
	}
	if _, err := SnapshotWordPressDatabase(t.Context(), logging.Secret("not a dsn at all"), "wp_"); err == nil ||
		!strings.Contains(err.Error(), "WORDPRESS_DATABASE_URL") {
		t.Fatalf("malformed dsn err = %v, want a WORDPRESS_DATABASE_URL validation error", err)
	}
}

func TestSnapshotWordPressDatabaseErrorsCarryNoSecretMaterial(t *testing.T) {
	// Nothing listens on port 1, so the dial fails fast. The password, the
	// user name and the host are all secret material: the error an operator
	// sees must name none of them.
	dsn := logging.Secret("secretuser:secretpass@tcp(127.0.0.1:1)/secretdb")
	_, err := SnapshotWordPressDatabase(t.Context(), dsn, "wp_")
	if err == nil {
		t.Fatal("snapshot against a closed port must fail")
	}
	msg := err.Error()
	for _, leak := range []string{"secretuser", "secretpass", "secretdb", "127.0.0.1"} {
		if strings.Contains(msg, leak) {
			t.Errorf("error %q leaks %q", msg, leak)
		}
	}
}

type recordingMySQLLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *recordingMySQLLogger) Print(v ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprint(v...))
}

// serveWordPressMySQL hands every connection to serve and returns the address
// for SnapshotWordPressDatabase.
func serveWordPressMySQL(t *testing.T, serve func(net.Conn)) logging.Secret {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serve(conn)
			_ = conn.Close()
		}
	}()
	return logging.Secret("user:pass@tcp(" + listener.Addr().String() + ")/wordpress")
}

func TestSnapshotWordPressDatabaseSurvivesAShortGreeting(t *testing.T) {
	dsn := serveWordPressMySQL(t, func(conn net.Conn) { _, _ = conn.Write([]byte{1, 0, 0, 0, 10}) })
	if _, err := SnapshotWordPressDatabase(t.Context(), dsn, "wp_"); err == nil {
		t.Fatal("snapshot from a server with a broken greeting must fail")
	}
}

func TestSnapshotWordPressDatabaseStopsAnEndlessPacket(t *testing.T) {
	const limit = 2 * MaxWXRBytes
	var sent atomic.Int64
	dsn := serveWordPressMySQL(t, func(conn net.Conn) {
		// A packet of the largest size says that another one continues it.
		part := make([]byte, 4+1<<24-1)
		part[0], part[1], part[2] = 0xff, 0xff, 0xff
		for seq := byte(0); sent.Load() < limit; seq++ {
			part[3] = seq
			n, err := conn.Write(part)
			sent.Add(int64(n))
			if err != nil {
				return
			}
		}
	})
	if _, err := SnapshotWordPressDatabase(t.Context(), dsn, "wp_"); !errors.Is(err, errWordPressDatabaseSize) {
		t.Errorf("err = %v, want %v", err, errWordPressDatabaseSize)
	}
	if got := sent.Load(); got >= limit {
		t.Errorf("the server could send %d MiB", got>>20)
	}
}

func TestWordPressDatabaseAddressCannotLoosenTheLimits(t *testing.T) {
	cfg, err := wordpressDatabaseConfig("user:pass@tcp(127.0.0.1:3306)/wordpress?allowAllFiles=true&compress=true", &wordpressReceived{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AllowAllFiles {
		t.Error("the server can ask for any local file")
	}
	if dsn := cfg.FormatDSN(); strings.Contains(dsn, "compress=true") {
		t.Errorf("compression is on in %q", dsn)
	}
}

func TestSnapshotWordPressDatabaseKeepsTheDriverQuiet(t *testing.T) {
	// A server that hangs up during the handshake is something the driver
	// reports to its logger, which writes to stderr unless the reader's own
	// configuration reaches the connection.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	logger := &recordingMySQLLogger{}
	if err := mysql.SetLogger(logger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mysql.SetLogger(log.New(os.Stderr, "[mysql] ", log.Ldate|log.Ltime)) })

	dsn := logging.Secret("user:pass@tcp(" + listener.Addr().String() + ")/wordpress")
	if _, err := SnapshotWordPressDatabase(t.Context(), dsn, "wp_"); err == nil {
		t.Fatal("snapshot from a server that hangs up must fail")
	}
	logger.mu.Lock()
	defer logger.mu.Unlock()
	if len(logger.lines) != 0 {
		t.Fatalf("driver logged %q, want nothing", logger.lines)
	}
}

func TestWordPressPostLinksMatchGetPermalink(t *testing.T) {
	terms := []wordpressTermRow{
		{id: 1, slug: "general", taxonomy: "category"},
		{id: 11, slug: "news", taxonomy: "category"},
		{id: 12, slug: "updates", taxonomy: "category", parent: 11},
		{id: 13, slug: "alpha", taxonomy: "category"},
		{id: 5, slug: "first-tag", taxonomy: "post_tag"},
	}
	posts := []wordpressPostRow{
		{id: 101, name: "article", postType: "post", status: "publish"},
		{id: 102, name: "loose", postType: "post", status: "publish"},
		{id: 103, name: "planned", postType: "post", status: "future"},
		{id: 201, name: "home", postType: "page", status: "publish"},
		{id: 202, name: "team", postType: "page", status: "publish", parent: 201},
		{id: 301, name: "photo", postType: "attachment", status: "inherit", parent: 101},
		{id: 302, name: "banner", postType: "attachment", status: "inherit", parent: 201},
		{id: 303, name: "2024", postType: "attachment", status: "inherit", parent: 202},
		{id: 304, name: "logo", postType: "attachment", status: "inherit"},
		{id: 305, name: "sketch", postType: "attachment", status: "inherit", parent: 103},
		{id: 306, name: "orphan", postType: "attachment", status: "inherit", parent: 999},
	}
	// The relationship rows come in the editor's order: WordPress picks the
	// lowest category id, not the first row and not the first name.
	relationships := []wordpressRelationshipRow{
		{objectID: 101, termID: 13, taxonomy: "category", name: "Alpha", slug: "alpha"},
		{objectID: 101, termID: 5, taxonomy: "post_tag", name: "First tag", slug: "first-tag"},
		{objectID: 101, termID: 12, taxonomy: "category", name: "Updates", slug: "updates"},
	}
	for _, tt := range []struct {
		structure string
		want      map[string]string
	}{
		{"/%category%/%postname%/", map[string]string{
			"101": "/news/updates/article/",
			"102": "/general/loose/",
			"103": "/?p=103",
			"201": "/",
			"202": "/home/team/",
			"301": "/news/updates/article/attachment/photo/",
			"302": "/home/attachment/banner/",
			"303": "/home/team/attachment/2024/",
			"304": "/logo/",
			"305": "/?attachment_id=305",
			"306": "/?attachment_id=306",
		}},
		{"/blog/%postname%", map[string]string{
			"101": "/blog/article",
			"202": "/home/team",
			"301": "/blog/article/photo",
			"302": "/home/banner",
			"303": "/home/team/attachment/2024",
			"304": "/logo",
		}},
		{"/index.php/%postname%/", map[string]string{
			"101": "/index.php/article/",
			"202": "/index.php/home/team/",
			"304": "/logo/",
		}},
		{"", map[string]string{
			"101": "/?p=101",
			"201": "/",
			"202": "/?page_id=202",
			"301": "/?attachment_id=301",
		}},
	} {
		t.Run(tt.structure, func(t *testing.T) {
			options := map[string]string{
				"home": "https://example.com", "siteurl": "https://example.com/wp", "permalink_structure": tt.structure,
				"default_category": "1", "show_on_front": "page", "page_on_front": "201",
			}
			snapshot := buildWordPressDatabaseSnapshot(options, nil, terms, posts, nil, relationships, nil)
			for _, item := range snapshot.document.items {
				id := item.fields["post_id"]
				if want, ok := tt.want[id]; ok && item.fields["link"] != "https://example.com"+want {
					t.Errorf("post %s link = %q, want %q", id, item.fields["link"], "https://example.com"+want)
				}
			}
		})
	}
}

func TestWordPressAttachmentFileURLMatchesUploadSettings(t *testing.T) {
	for _, tt := range []struct {
		name, uploadPath, uploadURLPath, file, want string
	}{
		{"default", "", "", "2024/01/a.png", "https://example.com/wp/wp-content/uploads/2024/01/a.png"},
		{"folder inside the installation", "files", "", "2024/01/a.png", "https://example.com/wp/files/2024/01/a.png"},
		{"server path", "/srv/uploads", "", "2024/01/a.png", "https://example.com/wp/wp-content/uploads/2024/01/a.png"},
		{"own address", "files", "https://cdn.example.com/u/", "2024/01/a.png", "https://cdn.example.com/u/2024/01/a.png"},
		{"file stored with its server path", "", "", "/var/www/wp-content/uploads/2008/01/a.png", "https://example.com/wp/wp-content/uploads/2008/01/a.png"},
		{"file stored below a server path", "/srv/uploads", "https://cdn.example.com/media", "/srv/uploads/2008/01/a.png", "https://cdn.example.com/media/2008/01/a.png"},
		{"file stored below a folder inside the installation", "files", "", "/var/www/files/2008/01/a.png", "https://example.com/wp/files/2008/01/a.png"},
		{"Windows server path", "files", "https://cdn.example.com/media", "C:/inetpub/wwwroot/files/2008/01/a.png", "https://cdn.example.com/media/2008/01/a.png"},
		{"Windows server path with backslashes", "", "", `C:\inetpub\wwwroot\wp-content\uploads\2008\a.png`, "https://example.com/wp/wp-content/uploads/2008/a.png"},
		{"folder of the same name inside the uploads", "files", "https://cdn.example.com/media", "2024/files/a.png", "https://cdn.example.com/media/2024/files/a.png"},
		{"own address without a scheme", "", "//cdn.example.com/u", "2024/01/a.png", "https://cdn.example.com/u/2024/01/a.png"},
		{"no stored file", "", "", "", "https://example.com/guid.png"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options := map[string]string{
				"home": "https://example.com", "siteurl": "https://example.com/wp",
				"upload_path": tt.uploadPath, "upload_url_path": tt.uploadURLPath,
			}
			posts := []wordpressPostRow{{id: 301, postType: "attachment", guid: "https://example.com/guid.png"}}
			meta := []wordpressPostmetaRow{{postID: 301, key: "_wp_attached_file", value: tt.file}}
			snapshot := buildWordPressDatabaseSnapshot(options, nil, nil, posts, meta, nil, nil)
			if got := snapshot.document.items[0].fields["attachment_url"]; got != tt.want {
				t.Errorf("attachment url = %q, want %q", got, tt.want)
			}
		})
	}
}

func testSnapshotDocument() DatabaseSnapshot {
	snapshot := DatabaseSnapshot{SiteURL: "https://wp.example.com"}
	snapshot.document.authors = append(snapshot.document.authors, map[string]string{
		"author_id": "1", "author_login": "admin", "author_email": "admin@example.com", "author_display_name": "Admin User",
	})
	snapshot.document.terms = append(snapshot.document.terms, wxrTermDefinition{flat: map[string]string{
		"term_id": "11", "term_taxonomy": "category", "term_slug": "news", "term_name": "News",
	}})
	item := wxrItem{
		fields: map[string]string{
			"post_id": "101", "post_type": "post", "status": "publish", "title": "Hello World",
			"post_name": "hello-world", "post_date": "2024-01-08 10:00:00", "post_date_gmt": "2024-01-08 10:00:00",
			"post_modified_gmt": "2024-01-08 10:00:00", "post_parent": "0", "menu_order": "0",
			"link": "https://wp.example.com/2024/01/hello-world/", "creator": "admin", "post_author": "1",
		},
		content: "<p>A plain post body.</p>",
		meta:    map[string]string{"_edit_last": "1"},
		terms:   []wxrTermRef{{Domain: "category", Nicename: "news", Name: "News"}},
	}
	item.comments = append(item.comments, "1001")
	snapshot.document.items = append(snapshot.document.items, item)
	return snapshot
}

func TestDatabaseSnapshotRoundTrip(t *testing.T) {
	snapshot := testSnapshotDocument()
	data, err := encodeDatabaseSnapshot(snapshot)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	back, err := decodeDatabaseSnapshot(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if back.SiteURL != snapshot.SiteURL {
		t.Fatalf("site url = %q", back.SiteURL)
	}
	if len(back.document.items) != 1 || len(back.document.authors) != 1 || len(back.document.terms) != 1 {
		t.Fatalf("document sizes = %d items %d authors %d terms", len(back.document.items), len(back.document.authors), len(back.document.terms))
	}
	item := back.document.items[0]
	if item.fields["post_id"] != "101" || item.content != "<p>A plain post body.</p>" ||
		item.meta["_edit_last"] != "1" || len(item.terms) != 1 || len(item.comments) != 1 {
		t.Fatalf("round-tripped item = %+v", item)
	}
	if _, err := decodeDatabaseSnapshot(strings.NewReader(`{"version":99}`)); err == nil {
		t.Fatal("a snapshot of another version must be rejected")
	}
	if _, err := decodeDatabaseSnapshot(strings.NewReader(`not json`)); err == nil {
		t.Fatal("a corrupt snapshot must be rejected")
	}
}

func TestScanDatabaseDocumentResumeDoesNotDoubleCount(t *testing.T) {
	snapshot := testSnapshotDocument()
	full := &scanState{}
	if err := scanDatabaseDocument(t.Context(), snapshot.document, 0, full, nil); err != nil {
		t.Fatalf("full scan: %v", err)
	}
	// Stop after each object, resume from there: the counts must be the same
	// as in a single pass. The document is an author, a term and a post.
	for stop := int64(1); stop <= 3; stop++ {
		state := &scanState{}
		err := scanDatabaseDocument(t.Context(), snapshot.document, 0, state, func(_ []ObjectIdentity, position int64) error {
			if position == stop {
				return errStopTestScan
			}
			return nil
		})
		if !errors.Is(err, errStopTestScan) {
			t.Fatalf("stop at %d: %v, want the checkpoint writer's error", stop, err)
		}
		if err := scanDatabaseDocument(t.Context(), snapshot.document, stop, state, nil); err != nil {
			t.Fatalf("resume at %d: %v", stop, err)
		}
		if !reflect.DeepEqual(state, full) {
			t.Errorf("resumed at %d = %+v, want the single-pass counts %+v", stop, state, full)
		}
	}
}

func leaveFinalizerGarbage() {
	type finalizedGarbage struct{ _ [32 << 20]byte }
	object := new(finalizedGarbage)
	runtime.SetFinalizer(object, func(*finalizedGarbage) {})
}

// heapInUse returns the heap size after finalizers left over by earlier work
// have run and their objects have been collected. One collection only queues
// those finalizers, so it can measure that garbage as the test's own heap.
// https://github.com/sillcms/sill/issues/1233
func heapInUse(t *testing.T) int64 {
	t.Helper()
	samples := []metrics.Sample{
		{Name: "/gc/finalizers/queued:finalizers"},
		{Name: "/gc/finalizers/executed:finalizers"},
	}
	for range 100 {
		runtime.GC()
		runtime.Gosched()
		metrics.Read(samples)
		if samples[0].Value.Uint64() == samples[1].Value.Uint64() {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			return int64(m.HeapAlloc)
		}
	}
	t.Fatal("finalizers did not finish")
	return 0
}

func TestDatabaseSnapshotKeepsCommentsSmall(t *testing.T) {
	const count = 200_000
	comments := make([]wordpressCommentRow, count)
	for i := range comments {
		comments[i] = wordpressCommentRow{id: int64(10_000_000 + i), postID: 101}
	}
	leaveFinalizerGarbage()
	posts := []wordpressPostRow{{id: 101, postType: "post", status: "publish", name: "hello"}}
	before := heapInUse(t)
	snapshot := buildWordPressDatabaseSnapshot(map[string]string{}, nil, nil, posts, nil, nil, comments)
	if each := (heapInUse(t) - before) / count; each > 100 {
		t.Errorf("a comment takes %d bytes", each)
	}
	if got := len(snapshot.document.items[0].comments); got != count {
		t.Errorf("comments = %d, want %d", got, count)
	}
	runtime.KeepAlive(comments)
}

var errStopTestScan = errTestStop{}

type errTestStop struct{}

func (errTestStop) Error() string { return "stop test scan" }

func TestCreateDatabaseScanWritesNoContent(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	before := contentTables(t, pool)

	run, err := s.CreateDatabaseScan(t.Context(), userID, testSnapshotDocument())
	if err != nil {
		t.Fatalf("CreateDatabaseScan: %v", err)
	}
	if run.Status != "queued" || run.Mode != "scan" || run.Source != "database" {
		t.Fatalf("run = %+v, want a queued database scan", run)
	}
	if run.SourceRef != "https://wp.example.com" {
		t.Fatalf("source ref = %q, want the site's canonical URL", run.SourceRef)
	}
	if run.Filename != "wordpress-database.json" {
		t.Fatalf("filename = %q", run.Filename)
	}
	if len(run.SHA256) != 64 || run.SizeBytes == 0 {
		t.Fatalf("sha256 %q size %d", run.SHA256, run.SizeBytes)
	}
	if _, err := driver.Open(t.Context(), KeyPrefix+"/"+run.ID.String()+".json"); err != nil {
		t.Fatalf("stored snapshot artifact: %v", err)
	}
	for table, want := range before {
		if got := tableCount(t, pool, table); got != want {
			t.Errorf("%s rows = %d, want unchanged %d", table, got, want)
		}
	}
}

func TestWorkerScansDatabaseSnapshotToSameReportShape(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	run, err := s.CreateDatabaseScan(t.Context(), userID, testSnapshotDocument())
	if err != nil {
		t.Fatalf("CreateDatabaseScan: %v", err)
	}
	if err := runScanJob(t, pool, driver, run); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != "scanned" || got.Report == nil {
		t.Fatalf("run = %q report %v", got.Status, got.Report)
	}
	r := got.Report
	if r.Posts != 1 || r.Pages != 0 || r.Comments != 1 || r.Categories != 1 || r.Authors != 1 {
		t.Fatalf("report = %+v", r)
	}
	if len(r.Permalinks.Objects) == 0 {
		t.Fatal("scan report has no permalink mappings")
	}
	var postMapping *PermalinkMapping
	for i := range r.Permalinks.Objects {
		if r.Permalinks.Objects[i].Kind == "post" {
			postMapping = &r.Permalinks.Objects[i]
		}
	}
	if postMapping == nil || postMapping.SourcePath != "/2024/01/hello-world/" {
		t.Fatalf("post permalink mapping = %+v", postMapping)
	}
	// The identity rows are the ones an import hydrates from: post, author,
	// term and the comment counted but left behind.
	rows, err := pool.Query(t.Context(), `SELECT kind, source_id FROM wordpress_import_map ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]int{}
	for rows.Next() {
		var kind, sourceID string
		if err := rows.Scan(&kind, &sourceID); err != nil {
			t.Fatal(err)
		}
		seen[kind]++
	}
	for kind, want := range map[string]int{"post": 1, "author": 1, "term": 1, "comment": 1} {
		if seen[kind] != want {
			t.Errorf("%s identities = %d, want %d (all kinds %+v)", kind, seen[kind], want, seen)
		}
	}
}

func TestDatabaseScanRunRetryResumesWithoutDuplication(t *testing.T) {
	s, pool, driver := newStore(t)
	userID := testdb.User(t, pool, "administrator")
	run, err := s.CreateDatabaseScan(t.Context(), userID, testSnapshotDocument())
	if err != nil {
		t.Fatalf("CreateDatabaseScan: %v", err)
	}
	// Seed the state an interrupted scan leaves: the first object committed
	// with its checkpoint, the run still unfinished.
	w := NewWorker(pool, driver)
	w.checkpointEvery = 1
	state := &scanState{}
	objects := state.processAuthor(testSnapshotDocument().document.authors[0])
	state.Elements = 1
	if err := w.saveCheckpoint(t.Context(), run.ID, "https://wp.example.com", state, objects, 1); err != nil {
		t.Fatalf("seed checkpoint: %v", err)
	}
	job := &river.Job[RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 2, MaxAttempts: MaxAttempts},
		Args:   RunArgs{RunID: run.ID},
	}
	if err := w.Work(t.Context(), job); err != nil {
		t.Fatalf("resumed scan job: %v", err)
	}
	got, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != "scanned" || got.Report == nil {
		t.Fatalf("run = %q", got.Status)
	}
	if got.Report.Posts != 1 || got.Report.Comments != 1 {
		t.Fatalf("resumed report = %+v, want the same counts as a fresh scan", got.Report)
	}
	rows, err := pool.Query(t.Context(), `SELECT kind, source_id, count(*) FROM wordpress_import_map GROUP BY 1, 2 HAVING count(*) > 1`)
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
		t.Errorf("identity %s/%s has %d rows after resume, want 1", kind, sourceID, n)
	}
}
