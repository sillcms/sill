package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/logging"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// The MySQL address the fixture tests use. Empty means skip cleanly: the
// proof is a real container the operator of the test starts.
const wordpressMySQLTestEnv = "TEST_WORDPRESS_DATABASE_URL"

func wordpressMySQLDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv(wordpressMySQLTestEnv)
	if dsn == "" {
		t.Skip(wordpressMySQLTestEnv + " is not set")
	}
	return dsn
}

type parityAuthor struct {
	id       int64
	login    string
	email    string
	display  string
	nicename string
}

type parityTerm struct {
	id       int64
	name     string
	slug     string
	taxonomy string
	parent   int64
}

type parityRef struct {
	domain   string
	nicename string
	name     string
}

type parityPost struct {
	id            int64
	author        int64
	date          string
	content       string
	title         string
	excerpt       string
	status        string
	password      string
	name          string
	parent        int64
	menuOrder     int64
	guid          string
	typ           string
	mime          string
	link          string
	attachmentURL string
	refs          []parityRef
	meta          [][2]string
	comments      []int64
}

func parityAuthors() []parityAuthor {
	return []parityAuthor{
		{id: 1, login: "admin", email: "admin@example.com", display: "Admin User", nicename: "admin"},
		{id: 2, login: "editorjane", email: "jane@example.com", display: "Jane Editor", nicename: "editorjane"},
	}
}

// parityUnexportedAuthors are accounts export_wp leaves out: one that never
// wrote anything, and one that only opened the editor.
func parityUnexportedAuthors() []parityAuthor {
	return []parityAuthor{
		{id: 3, login: "subscriber", email: "subscriber@example.com", display: "Sub Scriber", nicename: "subscriber"},
		{id: 4, login: "opened", email: "opened@example.com", display: "Opened Editor", nicename: "opened"},
	}
}

func parityTerms() []parityTerm {
	return []parityTerm{
		{id: 11, name: "News", slug: "news", taxonomy: "category"},
		{id: 12, name: "Updates", slug: "updates", taxonomy: "category", parent: 11},
		{id: 21, name: "Release", slug: "release", taxonomy: "post_tag"},
		{id: 22, name: "Featured", slug: "featured", taxonomy: "post_tag"},
		{id: 31, name: "Main Menu", slug: "main-menu", taxonomy: "nav_menu"},
	}
}

func parityPosts() []parityPost {
	return []parityPost{
		{
			id: 101, author: 1, date: "2024-01-08 10:00:00", title: "Hello World", status: "publish",
			name: "hello-world", typ: "post", link: "http://wp.example.com/2024/01/hello-world/",
			guid:    "http://wp.example.com/?p=101",
			content: "<!-- wp:heading --><h2>Hello</h2><!-- /wp:heading -->\n<!-- wp:paragraph --><p>A plain post body.</p><!-- /wp:paragraph -->",
			refs: []parityRef{
				{domain: "category", nicename: "news", name: "News"},
				{domain: "post_tag", nicename: "release", name: "Release"},
			},
			meta:     [][2]string{{"_edit_last", "1"}},
			comments: []int64{1001, 1002},
		},
		{
			id: 102, author: 2, date: "2024-03-15 12:00:00", title: "Dated Post", status: "publish",
			name: "dated-post", typ: "post", link: "http://wp.example.com/2024/03/dated-post/",
			guid: "http://wp.example.com/?p=102",
			refs: []parityRef{
				{domain: "category", nicename: "updates", name: "Updates"},
				{domain: "post_tag", nicename: "featured", name: "Featured"},
			},
			meta: [][2]string{
				{"_elementor_edit_mode", "builder"},
				{"_elementor_data", `[{"id":"abc","elType":"section"}]`},
			},
		},
		{
			id: 103, author: 1, date: "2024-03-18 09:00:00", title: "Draft Notes", status: "draft",
			name: "draft-notes", typ: "post", link: "http://wp.example.com/?p=103",
			guid: "http://wp.example.com/?p=103", content: "<p>Work in progress.</p>",
		},
		{
			id: 104, author: 1, date: "2024-01-20 10:00:00", title: "Protected Post", status: "publish",
			name: "protected-post", typ: "post", password: "secret", link: "http://wp.example.com/2024/01/protected-post/",
			guid: "http://wp.example.com/?p=104", content: "<p>This body needs the WordPress post password.</p>",
		},
		{
			id: 201, author: 1, date: "2024-01-02 08:00:00", title: "About", status: "publish",
			name: "about", typ: "page", link: "http://wp.example.com/about/",
			guid: "http://wp.example.com/?page_id=201", content: "<p>About us.</p>",
		},
		{
			id: 202, author: 1, date: "2024-01-02 08:05:00", title: "Home", status: "publish",
			name: "home", typ: "page", link: "http://wp.example.com/",
			guid: "http://wp.example.com/?page_id=202", content: "<p>Welcome.</p>",
		},
		{
			id: 203, author: 2, date: "2024-01-03 08:00:00", title: "Landing", status: "draft",
			name: "landing", typ: "page", link: "http://wp.example.com/?page_id=203",
			guid:    "http://wp.example.com/?page_id=203",
			content: `[et_pb_section][et_pb_row][et_pb_column type="4_4"][et_pb_text]Divi content[/et_pb_text][/et_pb_column][/et_pb_row][/et_pb_section]`,
			meta:    [][2]string{{"_et_pb_use_builder", "on"}},
		},
		{
			id: 301, author: 1, date: "2024-01-04 08:00:00", title: "Logo", status: "inherit",
			name: "logo", typ: "attachment", mime: "image/png", link: "http://wp.example.com/logo/",
			guid:          "http://wp.example.com/wp-content/uploads/2024/01/logo.png",
			attachmentURL: "http://wp.example.com/wp-content/uploads/2024/01/logo.png",
			meta:          [][2]string{{"_wp_attached_file", "2024/01/logo.png"}},
		},
		{
			id: 401, author: 1, date: "2024-01-05 08:00:00", title: "Home link", status: "publish",
			name: "home-link", typ: "nav_menu_item", menuOrder: 1, link: "http://wp.example.com/?p=401",
			guid: "http://wp.example.com/?p=401",
			refs: []parityRef{{domain: "nav_menu", nicename: "main-menu", name: "Main Menu"}},
			meta: [][2]string{
				{"_menu_item_type", "post_type"},
				{"_menu_item_object", "page"},
				{"_menu_item_object_id", "202"},
				{"_menu_item_menu_item_parent", "0"},
			},
		},
		{
			id: 402, author: 1, date: "2024-01-05 08:01:00", title: "About link", status: "publish",
			name: "about-link", typ: "nav_menu_item", menuOrder: 2, link: "http://wp.example.com/?p=402",
			guid: "http://wp.example.com/?p=402",
			refs: []parityRef{{domain: "nav_menu", nicename: "main-menu", name: "Main Menu"}},
			meta: [][2]string{
				{"_menu_item_type", "post_type"},
				{"_menu_item_object", "page"},
				{"_menu_item_object_id", "201"},
				{"_menu_item_menu_item_parent", "0"},
			},
		},
		{
			id: 501, author: 2, date: "2024-01-06 08:00:00", title: "Portfolio Piece", status: "publish",
			name: "portfolio-piece", typ: "portfolio", link: "http://wp.example.com/portfolio/portfolio-piece/",
			guid:    "http://wp.example.com/?post_type=portfolio&p=501",
			content: "[vc_row][vc_column][vc_column_text]Bakery content[/vc_column_text][/vc_column][/vc_row]",
		},
		{
			id: 601, author: 1, date: "2024-01-08 10:30:00", title: "Hello World revision", status: "inherit",
			name: "101-revision-v1", typ: "revision", parent: 101, link: "http://wp.example.com/?p=601",
			guid: "http://wp.example.com/?p=601", content: "<p>A revision body.</p>",
		},
		{
			id: 602, author: 4, date: "2024-01-08 10:40:00", title: "Auto Draft", status: "auto-draft",
			typ: "post", guid: "http://wp.example.com/?p=602",
		},
	}
}

// parityExported reports whether export_wp writes the post: it leaves out
// revisions and auto-drafts, which stay in the database fixture to prove the
// reader leaves them out too.
func parityExported(p parityPost) bool {
	return p.typ != "revision" && p.status != "auto-draft"
}

// parityWXR renders the fixture site as the export file WordPress would
// write for it. The links are the fixture's own, while the database source
// derives them from the permalink structure: the comparison only holds when
// the database derivation matches what WordPress itself produces.
func parityWXR() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
	<title>Example Site</title>
	<link>http://wp.example.com</link>
	<wp:wxr_version>1.2</wp:wxr_version>
	<wp:base_site_url>http://wp.example.com</wp:base_site_url>
`)
	esc := func(s string) string {
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
		return r.Replace(s)
	}
	for _, a := range parityAuthors() {
		fmt.Fprintf(&b, "\t<wp:author><wp:author_id>%d</wp:author_id><wp:author_login>%s</wp:author_login><wp:author_email>%s</wp:author_email><wp:author_display_name>%s</wp:author_display_name></wp:author>\n",
			a.id, esc(a.login), esc(a.email), esc(a.display))
	}
	slugByID := map[int64]string{}
	for _, term := range parityTerms() {
		slugByID[term.id] = term.slug
	}
	for _, term := range parityTerms() {
		parent := ""
		if term.parent != 0 {
			parent = slugByID[term.parent]
		}
		switch term.taxonomy {
		case "category":
			fmt.Fprintf(&b, "\t<wp:category><wp:term_id>%d</wp:term_id><wp:category_nicename>%s</wp:category_nicename><wp:category_parent>%s</wp:category_parent><wp:cat_name>%s</wp:cat_name></wp:category>\n",
				term.id, esc(term.slug), esc(parent), esc(term.name))
		case "post_tag":
			fmt.Fprintf(&b, "\t<wp:tag><wp:term_id>%d</wp:term_id><wp:tag_slug>%s</wp:tag_slug><wp:tag_name>%s</wp:tag_name></wp:tag>\n",
				term.id, esc(term.slug), esc(term.name))
		default:
			fmt.Fprintf(&b, "\t<wp:term><wp:term_id>%d</wp:term_id><wp:term_taxonomy>%s</wp:term_taxonomy><wp:term_slug>%s</wp:term_slug><wp:term_parent>%s</wp:term_parent><wp:term_name>%s</wp:term_name></wp:term>\n",
				term.id, esc(term.taxonomy), esc(term.slug), esc(parent), esc(term.name))
		}
	}
	for _, p := range parityPosts() {
		if !parityExported(p) {
			continue
		}
		creator := ""
		for _, a := range parityAuthors() {
			if a.id == p.author {
				creator = a.login
			}
		}
		fmt.Fprintf(&b, "\t<item>\n\t\t<title>%s</title>\n\t\t<link>%s</link>\n\t\t<dc:creator>%s</dc:creator>\n\t\t<guid isPermaLink=\"false\">%s</guid>\n",
			esc(p.title), esc(p.link), esc(creator), esc(p.guid))
		fmt.Fprintf(&b, "\t\t<content:encoded><![CDATA[%s]]></content:encoded>\n\t\t<excerpt:encoded><![CDATA[%s]]></excerpt:encoded>\n", p.content, p.excerpt)
		fmt.Fprintf(&b, "\t\t<wp:post_id>%d</wp:post_id>\n\t\t<wp:post_date>%s</wp:post_date>\n\t\t<wp:post_date_gmt>%s</wp:post_date_gmt>\n\t\t<wp:post_modified>%s</wp:post_modified>\n\t\t<wp:post_modified_gmt>%s</wp:post_modified_gmt>\n",
			p.id, p.date, p.date, p.date, p.date)
		fmt.Fprintf(&b, "\t\t<wp:post_name>%s</wp:post_name>\n\t\t<wp:status>%s</wp:status>\n\t\t<wp:post_parent>%d</wp:post_parent>\n\t\t<wp:menu_order>%d</wp:menu_order>\n\t\t<wp:post_type>%s</wp:post_type>\n\t\t<wp:post_password>%s</wp:post_password>\n\t\t<wp:is_sticky>0</wp:is_sticky>\n",
			esc(p.name), esc(p.status), p.parent, p.menuOrder, esc(p.typ), esc(p.password))
		for _, ref := range p.refs {
			fmt.Fprintf(&b, "\t\t<category domain=\"%s\" nicename=\"%s\">%s</category>\n", esc(ref.domain), esc(ref.nicename), esc(ref.name))
		}
		for _, m := range p.meta {
			fmt.Fprintf(&b, "\t\t<wp:postmeta><wp:meta_key>%s</wp:meta_key><wp:meta_value>%s</wp:meta_value></wp:postmeta>\n", esc(m[0]), esc(m[1]))
		}
		if p.attachmentURL != "" {
			fmt.Fprintf(&b, "\t\t<wp:attachment_url>%s</wp:attachment_url>\n", esc(p.attachmentURL))
		}
		for _, id := range p.comments {
			fmt.Fprintf(&b, "\t\t<wp:comment><wp:comment_id>%d</wp:comment_id><wp:comment_author>Visitor</wp:comment_author><wp:comment_author_email>visitor@example.com</wp:comment_author_email><wp:comment_date>2024-01-09 09:00:00</wp:comment_date><wp:comment_content>A comment.</wp:comment_content><wp:comment_approved>1</wp:comment_approved></wp:comment>\n", id)
		}
		b.WriteString("\t</item>\n")
	}
	b.WriteString("</channel>\n</rss>\n")
	return b.String()
}

const parityMySQLSchema = `
CREATE TABLE wp_options (
	option_id bigint unsigned NOT NULL AUTO_INCREMENT,
	option_name varchar(191) NOT NULL DEFAULT '',
	option_value longtext NOT NULL,
	autoload varchar(20) NOT NULL DEFAULT 'yes',
	PRIMARY KEY (option_id)
);
CREATE TABLE wp_users (
	ID bigint unsigned NOT NULL AUTO_INCREMENT,
	user_login varchar(60) NOT NULL DEFAULT '',
	user_pass varchar(255) NOT NULL DEFAULT '',
	user_nicename varchar(50) NOT NULL DEFAULT '',
	user_email varchar(100) NOT NULL DEFAULT '',
	user_registered datetime NOT NULL,
	display_name varchar(250) NOT NULL DEFAULT '',
	PRIMARY KEY (ID)
);
CREATE TABLE wp_posts (
	ID bigint unsigned NOT NULL AUTO_INCREMENT,
	post_author bigint unsigned NOT NULL DEFAULT 0,
	post_date datetime NOT NULL,
	post_date_gmt datetime NOT NULL,
	post_content longtext NOT NULL,
	post_title text NOT NULL,
	post_excerpt text NOT NULL,
	post_status varchar(20) NOT NULL DEFAULT 'publish',
	post_password varchar(255) NOT NULL DEFAULT '',
	post_name varchar(200) NOT NULL DEFAULT '',
	post_modified datetime NOT NULL,
	post_modified_gmt datetime NOT NULL,
	post_parent bigint unsigned NOT NULL DEFAULT 0,
	guid varchar(255) NOT NULL DEFAULT '',
	menu_order int NOT NULL DEFAULT 0,
	post_type varchar(20) NOT NULL DEFAULT 'post',
	post_mime_type varchar(100) NOT NULL DEFAULT '',
	PRIMARY KEY (ID)
);
CREATE TABLE wp_postmeta (
	meta_id bigint unsigned NOT NULL AUTO_INCREMENT,
	post_id bigint unsigned NOT NULL DEFAULT 0,
	meta_key varchar(255) DEFAULT NULL,
	meta_value longtext,
	PRIMARY KEY (meta_id)
);
CREATE TABLE wp_terms (
	term_id bigint unsigned NOT NULL AUTO_INCREMENT,
	name varchar(200) NOT NULL DEFAULT '',
	slug varchar(200) NOT NULL DEFAULT '',
	term_group bigint NOT NULL DEFAULT 0,
	PRIMARY KEY (term_id)
);
CREATE TABLE wp_term_taxonomy (
	term_taxonomy_id bigint unsigned NOT NULL AUTO_INCREMENT,
	term_id bigint unsigned NOT NULL DEFAULT 0,
	taxonomy varchar(32) NOT NULL DEFAULT '',
	description longtext NOT NULL,
	parent bigint unsigned NOT NULL DEFAULT 0,
	count bigint NOT NULL DEFAULT 0,
	PRIMARY KEY (term_taxonomy_id)
);
CREATE TABLE wp_term_relationships (
	object_id bigint unsigned NOT NULL DEFAULT 0,
	term_taxonomy_id bigint unsigned NOT NULL DEFAULT 0,
	term_order int NOT NULL DEFAULT 0,
	PRIMARY KEY (object_id, term_taxonomy_id)
);
CREATE TABLE wp_comments (
	comment_ID bigint unsigned NOT NULL AUTO_INCREMENT,
	comment_post_ID bigint unsigned NOT NULL DEFAULT 0,
	comment_author tinytext NOT NULL,
	comment_date datetime NOT NULL,
	comment_content text NOT NULL,
	comment_approved varchar(20) NOT NULL DEFAULT '1',
	PRIMARY KEY (comment_ID)
);
`

func parityMySQLInserts() []struct {
	query string
	args  []any
} {
	out := []struct {
		query string
		args  []any
	}{}
	add := func(query string, args ...any) {
		out = append(out, struct {
			query string
			args  []any
		}{query, args})
	}
	for _, opt := range [][2]string{
		{"siteurl", "http://wp.example.com"},
		{"home", "http://wp.example.com"},
		{"permalink_structure", "/%year%/%monthnum%/%postname%/"},
		{"show_on_front", "page"},
		{"page_on_front", "202"},
	} {
		add(`INSERT INTO wp_options (option_name, option_value, autoload) VALUES (?, ?, 'yes')`, opt[0], opt[1])
	}
	for _, a := range append(parityAuthors(), parityUnexportedAuthors()...) {
		add(`INSERT INTO wp_users (ID, user_login, user_pass, user_nicename, user_email, user_registered, display_name)
			VALUES (?, ?, '', ?, ?, '2024-01-01 00:00:00', ?)`,
			a.id, a.login, a.nicename, a.email, a.display)
	}
	for _, term := range parityTerms() {
		add(`INSERT INTO wp_terms (term_id, name, slug) VALUES (?, ?, ?)`, term.id, term.name, term.slug)
		add(`INSERT INTO wp_term_taxonomy (term_taxonomy_id, term_id, taxonomy, description, parent, count)
			VALUES (?, ?, ?, '', ?, 1)`, term.id*10, term.id, term.taxonomy, term.parent)
	}
	for _, p := range parityPosts() {
		add(`INSERT INTO wp_posts (ID, post_author, post_date, post_date_gmt, post_content, post_title, post_excerpt,
			post_status, post_password, post_name, post_modified, post_modified_gmt, post_parent, guid, menu_order, post_type, post_mime_type)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.id, p.author, p.date, p.date, p.content, p.title, p.excerpt, p.status, p.password, p.name,
			p.date, p.date, p.parent, p.guid, p.menuOrder, p.typ, p.mime)
		metaID := int64(0)
		for _, m := range p.meta {
			metaID++
			add(`INSERT INTO wp_postmeta (meta_id, post_id, meta_key, meta_value) VALUES (?, ?, ?, ?)`,
				p.id*100+metaID, p.id, m[0], m[1])
		}
		order := 0
		for _, ref := range p.refs {
			order++
			for _, term := range parityTerms() {
				if term.taxonomy == ref.domain && term.slug == ref.nicename {
					add(`INSERT INTO wp_term_relationships (object_id, term_taxonomy_id, term_order) VALUES (?, ?, ?)`,
						p.id, term.id*10, order)
				}
			}
		}
		for _, id := range p.comments {
			add(`INSERT INTO wp_comments (comment_ID, comment_post_ID, comment_author, comment_date, comment_content, comment_approved)
				VALUES (?, ?, 'Visitor', '2024-01-09 09:00:00', 'A comment.', '1')`, id, p.id)
		}
	}
	// Rows a real site has and export_wp's file does not carry into an import:
	// a meta row without a key, and a comment marked as spam.
	add(`INSERT INTO wp_postmeta (meta_id, post_id, meta_key, meta_value) VALUES (99001, 101, NULL, 'orphan')`)
	add(`INSERT INTO wp_comments (comment_ID, comment_post_ID, comment_author, comment_date, comment_content, comment_approved)
		VALUES (1003, 101, 'Spammer', '2024-01-09 09:05:00', 'Buy now.', 'spam')`)
	return out
}

// setupParityMySQL fills the database the env DSN names with the fixture
// site's schema and rows, and creates a user with only the SELECT privilege:
// the snapshot running as that user is the proof the read never writes.
func setupParityMySQL(t *testing.T, adminDSN string) (readOnly logging.Secret) {
	t.Helper()
	cfg, err := mysql.ParseDSN(adminDSN)
	if err != nil {
		t.Fatalf("parse %s: %v", wordpressMySQLTestEnv, err)
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, table := range []string{"wp_options", "wp_users", "wp_posts", "wp_postmeta", "wp_terms", "wp_term_taxonomy", "wp_term_relationships", "wp_comments"} {
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	for _, stmt := range strings.Split(parityMySQLSchema, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("schema: %v\nin %s", err, stmt)
		}
	}
	for _, insert := range parityMySQLInserts() {
		if _, err := db.ExecContext(ctx, insert.query, insert.args...); err != nil {
			t.Fatalf("insert: %v\nin %s", err, insert.query)
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE USER IF NOT EXISTS 'wp_readonly'@'%' IDENTIFIED BY 'readonly-test'`); err != nil {
		t.Fatalf("create read-only user: %v", err)
	}
	if _, err := db.ExecContext(ctx, `GRANT SELECT ON `+cfg.DBName+`.* TO 'wp_readonly'@'%'`); err != nil {
		t.Fatalf("grant select: %v", err)
	}
	ro := *cfg
	ro.User = "wp_readonly"
	ro.Passwd = "readonly-test"
	return logging.Secret(ro.FormatDSN())
}

func TestSnapshotWordPressDatabaseAsReadOnlyUser(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	snapshot, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
	if err != nil {
		t.Fatalf("snapshot as a SELECT-only user: %v", err)
	}
	if snapshot.SiteURL != "http://wp.example.com" {
		t.Fatalf("site url = %q", snapshot.SiteURL)
	}
	// A prefix no tables exist under is a clean error, not a partial scan.
	if _, err := SnapshotWordPressDatabase(t.Context(), readOnly, "missing_"); err == nil {
		t.Fatal("snapshot with an unknown prefix must fail")
	} else if strings.Contains(err.Error(), "wp_readonly") || strings.Contains(err.Error(), "readonly-test") {
		t.Fatalf("error leaks credential material: %v", err)
	}
}

func parityMySQLAdmin(t *testing.T, adminDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustExecMySQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func TestWordPressSnapshotTransaction(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	setupParityMySQL(t, adminDSN)
	admin := parityMySQLAdmin(t, adminDSN)
	conn, err := admin.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
		t.Fatal(err)
	}
	if err := beginWordPressSnapshot(t.Context(), conn); err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(t.Context()), "ROLLBACK") }()

	// The connection's user may write, so only the transaction can refuse. It
	// is another row than the edit below, which would wait for this one's lock.
	_, err = conn.ExecContext(t.Context(), `UPDATE wp_posts SET post_title = 'Changed' WHERE ID = 102`)
	var mysqlErr *mysql.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1792 {
		t.Errorf("write inside the snapshot: err = %v, want MySQL error 1792 (read-only transaction)", err)
	}

	mustExecMySQL(t, admin, `UPDATE wp_posts SET post_title = 'Edited meanwhile' WHERE ID = 101`)
	var title string
	if err := conn.QueryRowContext(t.Context(), `SELECT post_title FROM wp_posts WHERE ID = 101`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "Hello World" {
		t.Errorf("title inside the snapshot = %q, want the one from before the edit", title)
	}
}

func TestSnapshotWordPressDatabaseReadsAddressSettings(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	admin := parityMySQLAdmin(t, adminDSN)
	mustExecMySQL(t, admin, `UPDATE wp_options SET option_value = 'http://wp.example.com/core' WHERE option_name = 'siteurl'`)
	mustExecMySQL(t, admin, `UPDATE wp_options SET option_value = '/%category%/%postname%/' WHERE option_name = 'permalink_structure'`)
	mustExecMySQL(t, admin, `INSERT INTO wp_options (option_name, option_value) VALUES ('default_category', '11'), ('upload_path', 'files')`)

	snapshot, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snapshot.SiteURL != "http://wp.example.com" {
		t.Errorf("site url = %q, want the home address the export file carries", snapshot.SiteURL)
	}
	got := map[string]string{}
	for _, item := range snapshot.document.items {
		got[item.fields["post_id"]+" link"] = item.fields["link"]
		got[item.fields["post_id"]+" file"] = item.fields["attachment_url"]
	}
	for key, want := range map[string]string{
		"102 link": "http://wp.example.com/news/updates/dated-post/",
		"104 link": "http://wp.example.com/news/protected-post/",
		"301 file": "http://wp.example.com/core/files/2024/01/logo.png",
	} {
		if got[key] != want {
			t.Errorf("post %s = %q, want %q", key, got[key], want)
		}
	}
}

func TestSnapshotWordPressDatabaseStopsAtTheSizeLimit(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	const mib = 1 << 20
	for _, tt := range []struct {
		name string
		rows int
		size int
	}{
		{"many posts", 200, mib},
		{"one value", 1, 200 * mib},
	} {
		t.Run(tt.name, func(t *testing.T) {
			readOnly := setupParityMySQL(t, adminDSN)
			admin := parityMySQLAdmin(t, adminDSN)
			var packet int64
			if err := admin.QueryRowContext(t.Context(), `SELECT @@GLOBAL.max_allowed_packet`).Scan(&packet); err != nil {
				t.Fatal(err)
			}
			mustExecMySQL(t, admin, `SET GLOBAL max_allowed_packet = ?`, 512*mib)
			t.Cleanup(func() {
				_, _ = admin.ExecContext(context.WithoutCancel(t.Context()), `SET GLOBAL max_allowed_packet = ?`, packet)
			})
			big := parityMySQLAdmin(t, adminDSN)
			for i := range tt.rows {
				mustExecMySQL(t, big, `INSERT INTO wp_posts (ID, post_author, post_date, post_date_gmt, post_content, post_title, post_excerpt, post_modified, post_modified_gmt)
					VALUES (?, 1, now(), now(), REPEAT('x', ?), '', '', now(), now())`, 1000+i, tt.size)
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
			runtime.ReadMemStats(&after)
			if !errors.Is(err, errWordPressDatabaseSize) {
				t.Fatalf("err = %v, want %v", err, errWordPressDatabaseSize)
			}
			// Every allocation counts here, freed or not: the driver's buffers and
			// strings take about four times the 64 MiB limit, and a value read
			// whole takes over a gibibyte.
			if got := (after.TotalAlloc - before.TotalAlloc) / mib; got > 512 {
				t.Errorf("the refused read allocated %d MiB, want at most 512", got)
			}
		})
	}
}

func TestSnapshotWordPressDatabaseLeavesOtherMetaBehind(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	admin := parityMySQLAdmin(t, adminDSN)
	var post int64
	if err := admin.QueryRowContext(t.Context(), `SELECT min(ID) FROM wp_posts WHERE post_type = 'post' AND post_status = 'publish'`).Scan(&post); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"_billing_email": "buyer@example.com", "_elementor_data": "layout"} {
		mustExecMySQL(t, admin, `INSERT INTO wp_postmeta (post_id, meta_key, meta_value) VALUES (?, ?, ?)`, post, key, value)
	}
	snapshot, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snapshot.document.items {
		if item.fields["post_id"] != fmt.Sprint(post) {
			continue
		}
		if value, ok := item.meta["_billing_email"]; ok {
			t.Errorf("the snapshot holds a shop's order detail %q", value)
		}
		if value, ok := item.meta["_elementor_data"]; !ok || value != "" {
			t.Errorf("page builder key = %q, %v, want it without its value", value, ok)
		}
		return
	}
	t.Fatal("post not found")
}

// Rows of posts the export leaves out, or that are gone, do not count.
func TestSnapshotWordPressDatabaseIgnoresRowsWithoutAnExportedPost(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	big := parityMySQLAdmin(t, adminDSN)
	// The numbers 1 to 10,000,000 in SQL that MySQL and MariaDB share.
	digit := `(SELECT 0 n UNION SELECT 1 UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5 UNION SELECT 6 UNION SELECT 7 UNION SELECT 8 UNION SELECT 9)`
	numbers := `(SELECT 1 + a.n + 10*b.n + 100*c.n + 1000*d.n + 10000*e.n + 100000*f.n + 1000000*g.n seq FROM ` +
		digit + ` a, ` + digit + ` b, ` + digit + ` c, ` + digit + ` d, ` + digit + ` e, ` + digit + ` f, ` + digit + ` g) numbers WHERE seq <= ?`
	rows := MaxWXRBytes/wordpressRowCost + 1
	mustExecMySQL(t, big, `INSERT INTO wp_comments (comment_post_ID, comment_author, comment_date, comment_content)
		SELECT 900000, '', now(), '' FROM `+numbers, rows)
	mustExecMySQL(t, big, `INSERT INTO wp_term_relationships (object_id, term_taxonomy_id, term_order)
		SELECT 900000 + seq, (SELECT min(term_taxonomy_id) FROM wp_term_taxonomy), 0 FROM `+numbers, rows)
	if _, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_"); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
}

func compareParityDocuments(t *testing.T, snapshot DatabaseSnapshot, wxr string) {
	t.Helper()
	doc, err := parseWXRImportDocument(strings.NewReader(wxr))
	if err != nil {
		t.Fatalf("parse fixture wxr: %v", err)
	}
	db := snapshot.document
	// Compare what the import pipeline consumes: the same meta trimming and
	// comment dropping parseWXRImportDocument applies to the export. Comment
	// count parity is proven by the scan reports in the end-to-end test.
	for i := range db.items {
		db.items[i].meta = importMeta(db.items[i].meta)
		db.items[i].comments = nil
	}
	// Revisions never leave the database reader, and the export never carries
	// them. Everything else must match.
	wxrItems := map[string]wxrItem{}
	for _, item := range doc.items {
		wxrItems[item.fields["post_id"]] = item
	}
	if len(db.items) != len(wxrItems) {
		t.Fatalf("database items = %d, wxr non-revision items = %d", len(db.items), len(wxrItems))
	}
	// post_author is the database reader's bonus: the export format has no
	// element for it, and the pipeline only falls back to it when creator is
	// empty, which the export's dc:creator never is.
	fields := []string{"post_id", "status", "post_type", "post_modified_gmt", "post_modified", "attachment_url",
		"title", "creator", "post_name", "post_date_gmt", "post_date", "link", "post_password", "post_parent", "menu_order"}
	for _, item := range db.items {
		other, ok := wxrItems[item.fields["post_id"]]
		if !ok {
			t.Errorf("post %s only in the database document", item.fields["post_id"])
			continue
		}
		for _, field := range fields {
			if item.fields[field] != other.fields[field] {
				t.Errorf("post %s field %s: database %q, wxr %q", item.fields["post_id"], field, item.fields[field], other.fields[field])
			}
		}
		if item.content != other.content || item.excerpt != other.excerpt {
			t.Errorf("post %s body differs", item.fields["post_id"])
		}
		if fmt.Sprint(item.meta) != fmt.Sprint(other.meta) {
			t.Errorf("post %s meta: database %v, wxr %v", item.fields["post_id"], item.meta, other.meta)
		}
		refs := func(item wxrItem) []string {
			out := []string{}
			for _, ref := range item.terms {
				out = append(out, ref.Domain+"/"+ref.Nicename+"/"+ref.Name)
			}
			slices.Sort(out)
			return out
		}
		if fmt.Sprint(refs(item)) != fmt.Sprint(refs(other)) {
			t.Errorf("post %s terms: database %v, wxr %v", item.fields["post_id"], refs(item), refs(other))
		}
	}
	if len(db.authors) != len(doc.authors) {
		t.Fatalf("authors: database %d, wxr %d", len(db.authors), len(doc.authors))
	}
	for i, author := range db.authors {
		for _, key := range []string{"author_id", "author_login", "author_email", "author_display_name"} {
			if author[key] != doc.authors[i][key] {
				t.Errorf("author %d %s: database %q, wxr %q", i, key, author[key], doc.authors[i][key])
			}
		}
	}
	if len(db.terms) != len(doc.terms) {
		t.Fatalf("term definitions: database %d, wxr %d", len(db.terms), len(doc.terms))
	}
}

func TestSnapshotWordPressDatabaseMatchesWXRDocument(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	snapshot, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	compareParityDocuments(t, snapshot, parityWXR())
}

type parityOutcome struct {
	entries    []string
	entryTerms []string
	terms      []string
	users      []string
	menus      []string
	menuItems  []string
	redirects  []string
	media      []string
	report     ImportReport
	scanReport Report
}

func queryParityRows(t *testing.T, pool *pgxpool.Pool, query string) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), query)
	if err != nil {
		t.Fatalf("capture %s: %v", query, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		parts := []string{}
		for _, v := range rows.RawValues() {
			parts = append(parts, string(v))
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func captureParityOutcome(t *testing.T, pool *pgxpool.Pool, report ImportReport, scanReport Report) parityOutcome {
	t.Helper()
	return parityOutcome{
		entries: queryParityRows(t, pool, `SELECT type, lang, slug, title, status FROM entries`),
		entryTerms: queryParityRows(t, pool, `SELECT e.type, e.slug, t.taxonomy, t.slug
			FROM entry_terms et JOIN entries e ON e.id = et.entry_id JOIN terms t ON t.id = et.term_id`),
		terms: queryParityRows(t, pool, `SELECT taxonomy, lang, slug, name,
			coalesce((SELECT slug FROM terms p WHERE p.id = terms.parent_id), '') FROM terms`),
		users: queryParityRows(t, pool, `SELECT email, name, role FROM users`),
		menus: queryParityRows(t, pool, `SELECT location, lang, name FROM menus`),
		menuItems: queryParityRows(t, pool, `SELECT m.location, mi.position, mi.label,
			coalesce((SELECT e.slug FROM entries e WHERE e.id = mi.entry_id), ''), coalesce(mi.url, '')
			FROM menu_items mi JOIN menus m ON m.id = mi.menu_id`),
		redirects:  queryParityRows(t, pool, `SELECT source_path, target, status FROM redirects`),
		media:      queryParityRows(t, pool, `SELECT filename, mime, width, height FROM media`),
		report:     report,
		scanReport: scanReport,
	}
}

// parityMediaFetcher serves the fixture's one upload over the test server's
// loopback listener while every DNS answer points outside the loopback
// ranges, so the fetcher exercises its real public-address path.
func parityMediaFetcher(t *testing.T) (*mediaFetcher, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/wp-content/uploads/2024/01/logo.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG(t, 40, 30))
	}))
	t.Cleanup(server.Close)
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "wp.example.com" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return nil, fmt.Errorf("no such host %s", host)
	}
	dialer := &net.Dialer{}
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}
	return newMediaFetcherWithNet(lookup, dial), hits
}

// importParityRun drives the whole pipeline for one source and captures what
// it wrote. Both sources share every step after the artifact exists; the only
// difference is how the artifact was produced.
func importParityRun(t *testing.T, s *Store, pool *pgxpool.Pool, driver storage.Driver,
	fetcher *mediaFetcher, scan Run) parityOutcome {
	t.Helper()
	if err := runScanJob(t, pool, driver, scan); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	scanned, err := s.Get(t.Context(), scan.ID)
	if err != nil {
		t.Fatalf("Get scan: %v", err)
	}
	if scanned.Status != "scanned" || scanned.Report == nil {
		t.Fatalf("scan status = %q error %q", scanned.Status, scanned.Error)
	}
	run, err := s.StartImport(t.Context(), uuid.Nil, scan.ID, true)
	if err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	notify := &testdb.Notifier{}
	worker := newExecuteWorker(pool, driver, notify)
	worker.fetcher = fetcher
	if err := runExecuteWorker(t, worker, run); err != nil {
		t.Fatalf("execute job: %v", err)
	}
	finished, err := s.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("Get import: %v", err)
	}
	if finished.Status != "succeeded" || finished.ImportReport == nil {
		t.Fatalf("import status = %q error %q", finished.Status, finished.Error)
	}
	return captureParityOutcome(t, pool, *finished.ImportReport, *scanned.Report)
}

func TestWordPressDatabaseImportMatchesWXRImport(t *testing.T) {
	adminDSN := wordpressMySQLDSN(t)
	readOnly := setupParityMySQL(t, adminDSN)
	pool := testdb.Open(t)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(pool, testdb.Jobs(t, pool), driver)
	fetcher, hits := parityMediaFetcher(t)

	wxrScan, err := s.CreateWXRScan(t.Context(), uuid.Nil, "site-export.xml", strings.NewReader(parityWXR()), MaxWXRBytes)
	if err != nil {
		t.Fatalf("CreateWXRScan: %v", err)
	}
	wxrOutcome := importParityRun(t, s, pool, driver, fetcher, wxrScan)
	if hits.Swap(0) == 0 {
		t.Error("the WXR import never requested the fixture image")
	}

	// The database run starts over from empty tables, the way a real migration
	// would: nothing the WXR pass wrote may leak into the comparison.
	testdb.Reset(t, pool)

	snapshot, err := SnapshotWordPressDatabase(t.Context(), readOnly, "wp_")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	dbScan, err := s.CreateDatabaseScan(t.Context(), uuid.Nil, snapshot)
	if err != nil {
		t.Fatalf("CreateDatabaseScan: %v", err)
	}
	dbOutcome := importParityRun(t, s, pool, driver, fetcher, dbScan)
	if hits.Load() == 0 {
		t.Error("the database import never requested the fixture image")
	}

	for _, check := range []struct {
		name string
		a, b []string
	}{
		{"entries", wxrOutcome.entries, dbOutcome.entries},
		{"entry terms", wxrOutcome.entryTerms, dbOutcome.entryTerms},
		{"terms", wxrOutcome.terms, dbOutcome.terms},
		{"authors", wxrOutcome.users, dbOutcome.users},
		{"menus", wxrOutcome.menus, dbOutcome.menus},
		{"menu items", wxrOutcome.menuItems, dbOutcome.menuItems},
		{"redirects", wxrOutcome.redirects, dbOutcome.redirects},
		{"media", wxrOutcome.media, dbOutcome.media},
	} {
		if !slices.Equal(check.a, check.b) {
			t.Errorf("%s differ:\nwxr:      %v\ndatabase: %v", check.name, check.a, check.b)
		}
		if len(check.a) == 0 {
			t.Errorf("%s is empty in both outcomes, so the comparison proves nothing", check.name)
		}
	}
	wr, dr := wxrOutcome.scanReport, dbOutcome.scanReport
	if wr.Posts != dr.Posts || wr.Pages != dr.Pages || wr.Comments != dr.Comments ||
		wr.Categories != dr.Categories || wr.Tags != dr.Tags || wr.Authors != dr.Authors ||
		wr.Media != dr.Media || wr.Menus != dr.Menus || wr.UnsupportedContent != dr.UnsupportedContent ||
		fmt.Sprint(wr.UnsupportedPostTypes) != fmt.Sprint(dr.UnsupportedPostTypes) ||
		fmt.Sprint(wr.PageBuilders) != fmt.Sprint(dr.PageBuilders) {
		t.Errorf("scan reports differ:\nwxr:      %+v\ndatabase: %+v", wr, dr)
	}
	wp, dp := wxrOutcome.scanReport.Permalinks, dbOutcome.scanReport.Permalinks
	if fmt.Sprint(wp.Objects) != fmt.Sprint(dp.Objects) || wp.Kept != dp.Kept || wp.NeedRedirect != dp.NeedRedirect {
		t.Errorf("permalink reports differ:\nwxr:      %+v\ndatabase: %+v", wp, dp)
	}
	if wxrOutcome.report.EntriesCreated != dbOutcome.report.EntriesCreated ||
		wxrOutcome.report.TermsCreated != dbOutcome.report.TermsCreated ||
		wxrOutcome.report.UsersCreated != dbOutcome.report.UsersCreated ||
		wxrOutcome.report.MediaCreated != dbOutcome.report.MediaCreated ||
		wxrOutcome.report.MenusCreated != dbOutcome.report.MenusCreated ||
		wxrOutcome.report.MenuItemsCreated != dbOutcome.report.MenuItemsCreated ||
		wxrOutcome.report.RedirectsCreated != dbOutcome.report.RedirectsCreated ||
		wxrOutcome.report.ObjectsSkipped != dbOutcome.report.ObjectsSkipped {
		t.Errorf("import reports differ:\nwxr:      %+v\ndatabase: %+v", wxrOutcome.report, dbOutcome.report)
	}
}
