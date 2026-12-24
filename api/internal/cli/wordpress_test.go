package cli

import (
	"bytes"
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/importer"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func TestWordPressScanRequiresDatabaseURLBeforeAnyWork(t *testing.T) {
	t.Setenv("WORDPRESS_DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	code := Run([]string{"wordpress", "scan"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "WORDPRESS_DATABASE_URL") {
		t.Fatalf("stderr = %q, want it to name WORDPRESS_DATABASE_URL", stderr.String())
	}
}

func TestWordPressScanRejectsExtraArguments(t *testing.T) {
	t.Setenv("WORDPRESS_DATABASE_URL", "user:pass@tcp(127.0.0.1:1)/wordpress")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"wordpress", "scan", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2 for a usage error", code)
	}
}

func TestWordPressImportArgumentValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"wordpress", "import"}, &stdout, &stderr); code != 2 {
		t.Fatalf("no argument: exit = %d, want 2", code)
	}
	stderr.Reset()
	if code := Run([]string{"wordpress", "import", "not-a-uuid"}, &stdout, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "scan run id") {
		t.Fatalf("bad uuid: exit = %d stderr = %q", code, stderr.String())
	}
}

// The front door serves MEDIA_DIR to anyone.
func TestWordPressScanRefusesAPublicExportDirectory(t *testing.T) {
	media := t.TempDir()
	t.Setenv("DATABASE_URL", "postgres://127.0.0.1:1/none")
	t.Setenv("WORDPRESS_DATABASE_URL", "user:pass@tcp(127.0.0.1:1)/wordpress")
	t.Setenv("MEDIA_DIR", media)
	t.Setenv("EXPORT_DIR", filepath.Join(media, "exports"))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"wordpress", "scan"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "MEDIA_DIR") {
		t.Errorf("exit = %d, stderr %q, want a refusal that names MEDIA_DIR", code, stderr.String())
	}
}

func TestWordPressCommandsNeverPrintTheDSN(t *testing.T) {
	testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	t.Setenv("EXPORT_DIR", t.TempDir())
	t.Setenv("MEDIA_DIR", t.TempDir())
	for _, tt := range []struct {
		name, dsn, want string
	}{
		// Nothing listens on port 1, so the connection itself fails.
		{"unreachable", "secretuser:secretpass@tcp(127.0.0.1:1)/secretdb", "could not read the WordPress database"},
		{"malformed", "secretuser:secretpass@tcp(127.0.0.1:1)secretdb", "not a valid MySQL DSN"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("WORDPRESS_DATABASE_URL", tt.dsn)
			var stdout, stderr bytes.Buffer
			if code := Run([]string{"wordpress", "scan"}, &stdout, &stderr); code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			// Without this the command could have stopped before it used the DSN.
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.want)
			}
			for _, leak := range []string{"secretuser", "secretpass", "secretdb", "127.0.0.1"} {
				if strings.Contains(stdout.String()+stderr.String(), leak) {
					t.Errorf("output leaks %q: stdout %q stderr %q", leak, stdout.String(), stderr.String())
				}
			}
		})
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// setupCLIWordPressFixture writes the smallest complete WordPress schema the
// snapshot reader queries, with one of each object the scan counts.
func setupCLIWordPressFixture(t *testing.T, dsn string) {
	t.Helper()
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	statements := []string{
		`DROP TABLE IF EXISTS wp_options`, `DROP TABLE IF EXISTS wp_users`, `DROP TABLE IF EXISTS wp_posts`,
		`DROP TABLE IF EXISTS wp_postmeta`, `DROP TABLE IF EXISTS wp_terms`, `DROP TABLE IF EXISTS wp_term_taxonomy`,
		`DROP TABLE IF EXISTS wp_term_relationships`, `DROP TABLE IF EXISTS wp_comments`,
		`CREATE TABLE wp_options (option_id bigint unsigned NOT NULL AUTO_INCREMENT, option_name varchar(191) NOT NULL DEFAULT '', option_value longtext NOT NULL, autoload varchar(20) NOT NULL DEFAULT 'yes', PRIMARY KEY (option_id))`,
		`CREATE TABLE wp_users (ID bigint unsigned NOT NULL AUTO_INCREMENT, user_login varchar(60) NOT NULL DEFAULT '', user_pass varchar(255) NOT NULL DEFAULT '', user_nicename varchar(50) NOT NULL DEFAULT '', user_email varchar(100) NOT NULL DEFAULT '', user_registered datetime NOT NULL, display_name varchar(250) NOT NULL DEFAULT '', PRIMARY KEY (ID))`,
		`CREATE TABLE wp_posts (ID bigint unsigned NOT NULL AUTO_INCREMENT, post_author bigint unsigned NOT NULL DEFAULT 0, post_date datetime NOT NULL, post_date_gmt datetime NOT NULL, post_content longtext NOT NULL, post_title text NOT NULL, post_excerpt text NOT NULL, post_status varchar(20) NOT NULL DEFAULT 'publish', post_password varchar(255) NOT NULL DEFAULT '', post_name varchar(200) NOT NULL DEFAULT '', post_modified datetime NOT NULL, post_modified_gmt datetime NOT NULL, post_parent bigint unsigned NOT NULL DEFAULT 0, guid varchar(255) NOT NULL DEFAULT '', menu_order int NOT NULL DEFAULT 0, post_type varchar(20) NOT NULL DEFAULT 'post', post_mime_type varchar(100) NOT NULL DEFAULT '', PRIMARY KEY (ID))`,
		`CREATE TABLE wp_postmeta (meta_id bigint unsigned NOT NULL AUTO_INCREMENT, post_id bigint unsigned NOT NULL DEFAULT 0, meta_key varchar(255) DEFAULT NULL, meta_value longtext, PRIMARY KEY (meta_id))`,
		`CREATE TABLE wp_terms (term_id bigint unsigned NOT NULL AUTO_INCREMENT, name varchar(200) NOT NULL DEFAULT '', slug varchar(200) NOT NULL DEFAULT '', term_group bigint NOT NULL DEFAULT 0, PRIMARY KEY (term_id))`,
		`CREATE TABLE wp_term_taxonomy (term_taxonomy_id bigint unsigned NOT NULL AUTO_INCREMENT, term_id bigint unsigned NOT NULL DEFAULT 0, taxonomy varchar(32) NOT NULL DEFAULT '', description longtext NOT NULL, parent bigint unsigned NOT NULL DEFAULT 0, count bigint NOT NULL DEFAULT 0, PRIMARY KEY (term_taxonomy_id))`,
		`CREATE TABLE wp_term_relationships (object_id bigint unsigned NOT NULL DEFAULT 0, term_taxonomy_id bigint unsigned NOT NULL DEFAULT 0, term_order int NOT NULL DEFAULT 0, PRIMARY KEY (object_id, term_taxonomy_id))`,
		`CREATE TABLE wp_comments (comment_ID bigint unsigned NOT NULL AUTO_INCREMENT, comment_post_ID bigint unsigned NOT NULL DEFAULT 0, comment_author tinytext NOT NULL, comment_date datetime NOT NULL, comment_content text NOT NULL, comment_approved varchar(20) NOT NULL DEFAULT '1', PRIMARY KEY (comment_ID))`,
		`INSERT INTO wp_options (option_name, option_value, autoload) VALUES
			('siteurl', 'http://wp.example.com', 'yes'), ('home', 'http://wp.example.com', 'yes'),
			('permalink_structure', '/%year%/%monthnum%/%postname%/', 'yes'), ('show_on_front', 'posts', 'yes')`,
		`INSERT INTO wp_users (ID, user_login, user_pass, user_nicename, user_email, user_registered, display_name)
			VALUES (1, 'admin', '', 'admin', 'admin@example.com', '2024-01-01 00:00:00', 'Admin User')`,
		`INSERT INTO wp_terms (term_id, name, slug) VALUES (11, 'News', 'news')`,
		`INSERT INTO wp_term_taxonomy (term_taxonomy_id, term_id, taxonomy, description, parent, count) VALUES (110, 11, 'category', '', 0, 1)`,
		`INSERT INTO wp_posts (ID, post_author, post_date, post_date_gmt, post_content, post_title, post_excerpt,
			post_status, post_password, post_name, post_modified, post_modified_gmt, post_parent, guid, menu_order, post_type, post_mime_type)
			VALUES (101, 1, '2024-01-08 10:00:00', '2024-01-08 10:00:00', '<p>A plain post body.</p>', 'Hello World', '',
			'publish', '', 'hello-world', '2024-01-08 10:00:00', '2024-01-08 10:00:00', 0, 'http://wp.example.com/?p=101', 0, 'post', '')`,
		`INSERT INTO wp_term_relationships (object_id, term_taxonomy_id, term_order) VALUES (101, 110, 1)`,
		`INSERT INTO wp_comments (comment_ID, comment_post_ID, comment_author, comment_date, comment_content, comment_approved)
			VALUES (1001, 101, 'Visitor', '2024-01-09 09:00:00', 'A comment.', '1')`,
	}
	for _, stmt := range statements {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %v\nin %s", err, stmt)
		}
	}
}

// TestWordPressScanCommandEndToEnd drives the operator flow: the CLI reads
// the database, writes the scan run and artifact, and waits; a server-side
// worker (played by the test) scans it. This is the proof that the command
// wires the secret environment variable, the export storage and the job
// pipeline together without leaking the DSN.
func TestWordPressScanCommandEndToEnd(t *testing.T) {
	mysqlDSN := os.Getenv("TEST_WORDPRESS_DATABASE_URL")
	if mysqlDSN == "" {
		t.Skip("TEST_WORDPRESS_DATABASE_URL is not set")
	}
	pgURL := os.Getenv("TEST_DATABASE_URL")
	if pgURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	setupCLIWordPressFixture(t, mysqlDSN)
	exportDir := t.TempDir()
	t.Setenv("DATABASE_URL", pgURL)
	t.Setenv("WORDPRESS_DATABASE_URL", mysqlDSN)
	t.Setenv("EXPORT_DIR", exportDir)
	t.Setenv("MEDIA_DIR", t.TempDir())

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := testdb.Open(t)
	var lastJob int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM river_job`).Scan(&lastJob); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run([]string{"wordpress", "scan"}, &stdout, &stderr)
	}()
	// Wait for the scan job the command queued, then play the server's worker.
	var runID string
	for deadline := time.Now().Add(15 * time.Second); ; {
		if err := pool.QueryRow(ctx, `SELECT args->>'run_id' FROM river_job WHERE kind = 'wordpress_import_scan' AND id > $1 ORDER BY id LIMIT 1`, lastJob).Scan(&runID); err == nil && runID != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the command queued no scan job")
		}
		time.Sleep(100 * time.Millisecond)
	}
	driver, err := storage.NewLocal(exportDir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := uuid.Parse(runID)
	if err != nil {
		t.Fatal(err)
	}
	worker := importer.NewWorker(pool, driver)
	if err := worker.Work(ctx, &river.Job[importer.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: importer.MaxAttempts},
		Args:   importer.RunArgs{RunID: id},
	}); err != nil {
		t.Fatalf("scan job: %v", err)
	}

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the command did not finish after the scan completed")
	}
	out := stdout.String()
	if !strings.Contains(out, "scan finished: 1 posts, 0 pages, 0 media, 1 categories, 0 tags, 1 authors, 0 menus, 1 comments") {
		t.Fatalf("stdout = %q", out)
	}
	source, err := mysql.ParseDSN(mysqlDSN)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []struct {
		name  string
		value string
	}{
		{"database address", source.Addr},
		{"database password", source.Passwd},
	}
	for _, secret := range secrets {
		if secret.value != "" && strings.Contains(out+stderr.String(), secret.value) {
			t.Errorf("output leaks the %s", secret.name)
		}
	}
	files := 0
	if err := filepath.WalkDir(exportDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(path)
		for _, secret := range secrets {
			if secret.value != "" && bytes.Contains(data, []byte(secret.value)) {
				t.Errorf("the artifact holds the %s", secret.name)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Error("the scan stored no artifact")
	}
	var runSource string
	if err := pool.QueryRow(ctx, `SELECT source FROM wordpress_import_runs WHERE id = $1`, id).Scan(&runSource); err != nil || runSource != "database" {
		t.Errorf("run source = %q, %v, want database", runSource, err)
	}
}
