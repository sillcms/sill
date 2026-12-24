package importer

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	mysql "github.com/go-sql-driver/mysql"

	"gocms/api/internal/logging"
)

var (
	wordpressTablePrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	wordpressWindowsPathPattern = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	wordpressNumericSlugPattern = regexp.MustCompile(`^[0-9]+$`)
)

var (
	errWordPressDatabaseConnect = errors.New("could not connect to the WordPress database")
	errWordPressDatabaseRead    = errors.New("could not read the WordPress database")
	errWordPressDatabaseSchema  = errors.New("the database does not have the WordPress tables for this table prefix")
	errWordPressDatabaseSize    = errors.New("the WordPress database is too large or complex to scan")
)

// wordpressExportedPosts selects the posts export_wp writes: every type except
// the core ones registered with can_export off, and no auto-drafts. A plugin
// that turns can_export off for its own type leaves no trace in the database,
// so its posts are read.
const wordpressExportedPosts = `post_type NOT IN ('revision', 'customize_changeset', 'oembed_cache', 'user_request')
	AND post_status <> 'auto-draft'`

// The post meta the import and the scan report use: importMeta and the file name
// of an attachment, and the keys detectBuilders looks for, whose values are not
// read. The rest can hold private data, such as a shop's orders.
const (
	wordpressImportedMeta = `(pm.meta_key IN ('_wp_attached_file', '_thumbnail_id', '_wp_attachment_image_alt')
		OR LEFT(pm.meta_key, 11) = '_menu_item_')`
	wordpressBuilderMeta = `(LEFT(pm.meta_key, 11) = '_elementor_' OR LEFT(pm.meta_key, 7) = '_et_pb_'
		OR LEFT(pm.meta_key, 8) = '_wpb_vc_')`
)

// wordpressReadBudget is the text a snapshot may still hold in memory. Every
// read spends from it row by row, so an oversized database stops the read
// instead of filling memory until the artifact can be measured.
type wordpressReadBudget int64

// wordpressRowCost stands for what a row takes besides its text, so millions
// of nearly empty rows run out as well.
const wordpressRowCost = 32

// wordpressLongTextLimit cuts a longtext value on the server, in characters. A
// value that reaches it is over the whole budget, so a cut value never enters
// a snapshot.
const wordpressLongTextLimit = MaxWXRBytes + 1

func (b *wordpressReadBudget) spend(values ...string) error {
	*b -= wordpressRowCost
	for _, value := range values {
		*b -= wordpressReadBudget(len(value))
	}
	if *b < 0 {
		return errWordPressDatabaseSize
	}
	return nil
}

type wordpressTables struct {
	options           string
	users             string
	posts             string
	postmeta          string
	terms             string
	termTaxonomy      string
	termRelationships string
	comments          string
}

// wordpressTableNames quotes the fixed table suffixes under the operator's
// prefix. The pattern above is what makes the prefix safe as an identifier:
// it cannot close the backtick or add SQL syntax. Values never use this path;
// they are always query parameters.
func wordpressTableNames(prefix string) (wordpressTables, error) {
	if !wordpressTablePrefixPattern.MatchString(prefix) {
		return wordpressTables{}, ValidationError{Msg: "table prefix may contain only letters, numbers and underscores", Field: "table-prefix"}
	}
	table := func(suffix string) string { return "`" + prefix + suffix + "`" }
	return wordpressTables{
		options:           table("options"),
		users:             table("users"),
		posts:             table("posts"),
		postmeta:          table("postmeta"),
		terms:             table("terms"),
		termTaxonomy:      table("term_taxonomy"),
		termRelationships: table("term_relationships"),
		comments:          table("comments"),
	}, nil
}

type wordpressUserRow struct {
	id          int64
	login       string
	email       string
	displayName string
	nicename    string
}

type wordpressTermRow struct {
	id          int64
	name        string
	slug        string
	taxonomy    string
	description string
	parent      int64
}

type wordpressPostRow struct {
	id          int64
	author      int64
	date        time.Time
	dateGMT     time.Time
	content     string
	title       string
	excerpt     string
	status      string
	password    string
	name        string
	parent      int64
	guid        string
	menuOrder   int64
	postType    string
	modified    time.Time
	modifiedGMT time.Time
	mimeType    string
}

type wordpressPostmetaRow struct {
	postID int64
	key    string
	value  string
}

type wordpressRelationshipRow struct {
	objectID int64
	termID   int64
	taxonomy string
	name     string
	slug     string
}

type wordpressCommentRow struct {
	id     int64
	postID int64
}

type wordpressLinkSettings struct {
	home               string
	siteURL            string
	permalinkStructure string
	defaultCategory    string
	uploadPath         string
	uploadURLPath      string
	showOnFront        string
	pageOnFront        int64
}

func wordpressDatabaseError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1146:
			return errWordPressDatabaseSchema
		case 1044, 1045, 1142, 1226:
			return errWordPressDatabaseConnect
		}
	}
	return errWordPressDatabaseRead
}

func wordpressRowsError(err error) error {
	if err == nil {
		return nil
	}
	return wordpressDatabaseError(err)
}

// SnapshotWordPressDatabase reads the WordPress tables under tablePrefix in
// one read-only transaction with a consistent snapshot and normalizes them to
// the document shape the importer already uses. dsn is the go-sql-driver MySQL
// DSN read by the CLI; it never enters the snapshot, a run row or an error.
func SnapshotWordPressDatabase(ctx context.Context, dsn logging.Secret, tablePrefix string) (_ DatabaseSnapshot, err error) {
	tables, err := wordpressTableNames(tablePrefix)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	if strings.TrimSpace(string(dsn)) == "" {
		return DatabaseSnapshot{}, ValidationError{Msg: "WORDPRESS_DATABASE_URL is required", Field: "WORDPRESS_DATABASE_URL"}
	}
	received := &wordpressReceived{}
	defer func() {
		if err != nil && received.bytes.Load() > wordpressReceiveLimit {
			err = errWordPressDatabaseSize
		}
	}()
	cfg, err := wordpressDatabaseConfig(dsn, received)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	// The DSN form has no logger, so sql.Open would log to stderr.
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return DatabaseSnapshot{}, errWordPressDatabaseConnect
	}
	db := sql.OpenDB(connector)
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return DatabaseSnapshot{}, wordpressDatabaseError(err)
	}
	defer func() { _ = conn.Close() }()
	if err := beginWordPressSnapshot(ctx, conn); err != nil {
		return DatabaseSnapshot{}, wordpressDatabaseError(err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	budget := wordpressReadBudget(MaxWXRBytes)
	options, err := readWordPressOptions(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	users, err := readWordPressUsers(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	terms, err := readWordPressTerms(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	posts, err := readWordPressPosts(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	meta, err := readWordPressPostmeta(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	relationships, err := readWordPressRelationships(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	comments, err := readWordPressComments(ctx, conn, tables, &budget)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	if len(posts) > maxWXRItems {
		return DatabaseSnapshot{}, errWordPressDatabaseSize
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return DatabaseSnapshot{}, wordpressDatabaseError(err)
	}
	committed = true
	return buildWordPressDatabaseSnapshot(options, users, terms, posts, meta, relationships, comments), nil
}

// wordpressReceiveLimit stops a server that sends more than any database
// within the read budget needs: the driver holds a whole packet in memory
// before the budget sees it. The margin is for the handshake, TLS and rows that
// take more than wordpressRowCost besides their text.
const wordpressReceiveLimit = MaxWXRBytes + 4<<20

type wordpressReceived struct{ bytes atomic.Int64 }

type wordpressConn struct {
	net.Conn
	received *wordpressReceived
}

func (c wordpressConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.received.bytes.Add(int64(n)) > wordpressReceiveLimit {
		return 0, errWordPressDatabaseSize
	}
	return n, err
}

func wordpressDatabaseConfig(dsn logging.Secret, received *wordpressReceived) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(string(dsn))
	if err != nil {
		return nil, ValidationError{Msg: "WORDPRESS_DATABASE_URL is not a valid MySQL DSN", Field: "WORDPRESS_DATABASE_URL"}
	}
	cfg.ParseTime = true
	cfg.Logger = &mysql.NopLogger{}
	// A server could ask for any file this process can read.
	cfg.AllowAllFiles = false
	// Compressed data would pass wordpressReceiveLimit before it is unpacked.
	if err := cfg.Apply(mysql.EnableCompression(false)); err != nil {
		return nil, err
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = time.Minute
	}
	if cfg.WriteTimeout == 0 {
		cfg.WriteTimeout = time.Minute
	}
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: cfg.Timeout}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return wordpressConn{Conn: conn, received: received}, nil
	}
	return cfg, nil
}

// beginWordPressSnapshot starts the transaction all reads share. MySQL ignores
// WITH CONSISTENT SNAPSHOT under any isolation level but REPEATABLE READ, and
// the server's default can be another one.
func beginWordPressSnapshot(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY, WITH CONSISTENT SNAPSHOT")
	return err
}

func readWordPressOptions(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) (map[string]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT option_name, LEFT(option_value, ?) FROM `+tables.options+`
		WHERE option_name IN (?, ?, ?, ?, ?, ?, ?, ?)`, wordpressLongTextLimit,
		"siteurl", "home", "permalink_structure", "default_category", "upload_path", "upload_url_path", "show_on_front", "page_on_front")
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(name, value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressUsers(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressUserRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT ID, user_login, user_email, display_name, user_nicename
		FROM `+tables.users+`
		WHERE ID IN (SELECT post_author FROM `+tables.posts+` WHERE `+wordpressExportedPosts+`)
		ORDER BY ID`)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressUserRow{}
	for rows.Next() {
		var row wordpressUserRow
		if err := rows.Scan(&row.id, &row.login, &row.email, &row.displayName, &row.nicename); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(row.login, row.email, row.displayName, row.nicename); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressTerms(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressTermRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT t.term_id, t.name, t.slug, tt.taxonomy, LEFT(tt.description, ?), tt.parent
		FROM `+tables.terms+` t
		JOIN `+tables.termTaxonomy+` tt ON tt.term_id = t.term_id
		ORDER BY t.term_id, tt.term_taxonomy_id`, wordpressLongTextLimit)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressTermRow{}
	for rows.Next() {
		var row wordpressTermRow
		if err := rows.Scan(&row.id, &row.name, &row.slug, &row.taxonomy, &row.description, &row.parent); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(row.name, row.slug, row.taxonomy, row.description); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressPosts(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressPostRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT ID, post_author, post_date, post_date_gmt, LEFT(post_content, ?),
			post_title, post_excerpt, post_status, post_password, post_name, post_parent, guid,
			menu_order, post_type, post_modified, post_modified_gmt, post_mime_type
		FROM `+tables.posts+`
		WHERE `+wordpressExportedPosts+`
		ORDER BY ID`, wordpressLongTextLimit)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressPostRow{}
	for rows.Next() {
		var row wordpressPostRow
		if err := rows.Scan(&row.id, &row.author, &row.date, &row.dateGMT, &row.content,
			&row.title, &row.excerpt, &row.status, &row.password, &row.name, &row.parent, &row.guid,
			&row.menuOrder, &row.postType, &row.modified, &row.modifiedGMT, &row.mimeType); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(row.content, row.title, row.excerpt, row.status, row.password, row.name,
			row.guid, row.postType, row.mimeType); err != nil {
			return nil, err
		}
		out = append(out, row)
		if len(out) > maxWXRItems {
			return nil, errWordPressDatabaseSize
		}
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressPostmeta(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressPostmetaRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT pm.post_id, pm.meta_key, IF(`+wordpressImportedMeta+`, LEFT(pm.meta_value, ?), '')
		FROM `+tables.postmeta+` pm
		JOIN `+tables.posts+` p ON p.ID = pm.post_id
		WHERE (`+wordpressImportedMeta+` OR `+wordpressBuilderMeta+`) AND `+wordpressExportedPosts+`
		ORDER BY pm.post_id, pm.meta_id`, wordpressLongTextLimit)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressPostmetaRow{}
	for rows.Next() {
		var row wordpressPostmetaRow
		var value sql.NullString
		if err := rows.Scan(&row.postID, &row.key, &value); err != nil {
			return nil, wordpressRowsError(err)
		}
		row.value = value.String
		if err := budget.spend(row.key, row.value); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressRelationships(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressRelationshipRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT tr.object_id, t.term_id, tt.taxonomy, t.name, t.slug
		FROM `+tables.termRelationships+` tr
		JOIN `+tables.termTaxonomy+` tt ON tt.term_taxonomy_id = tr.term_taxonomy_id
		JOIN `+tables.terms+` t ON t.term_id = tt.term_id
		JOIN `+tables.posts+` p ON p.ID = tr.object_id
		WHERE `+wordpressExportedPosts+`
		ORDER BY tr.object_id, tr.term_order, tt.term_taxonomy_id`)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressRelationshipRow{}
	for rows.Next() {
		var row wordpressRelationshipRow
		if err := rows.Scan(&row.objectID, &row.termID, &row.taxonomy, &row.name, &row.slug); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(row.taxonomy, row.name, row.slug); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressComments(ctx context.Context, conn *sql.Conn, tables wordpressTables, budget *wordpressReadBudget) ([]wordpressCommentRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT c.comment_ID, c.comment_post_ID
		FROM `+tables.comments+` c
		JOIN `+tables.posts+` p ON p.ID = c.comment_post_ID
		WHERE c.comment_approved <> ? AND `+wordpressExportedPosts+`
		ORDER BY c.comment_ID`, "spam")
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressCommentRow{}
	for rows.Next() {
		var row wordpressCommentRow
		if err := rows.Scan(&row.id, &row.postID); err != nil {
			return nil, wordpressRowsError(err)
		}
		if err := budget.spend(); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func mysqlDatetime(value time.Time) string {
	if value.IsZero() || value.Year() == 0 {
		return ""
	}
	return value.Format("2006-01-02 15:04:05")
}

func buildWordPressDatabaseSnapshot(options map[string]string, users []wordpressUserRow, terms []wordpressTermRow,
	posts []wordpressPostRow, postmeta []wordpressPostmetaRow, relationships []wordpressRelationshipRow, comments []wordpressCommentRow) DatabaseSnapshot {
	settings := wordpressLinkSettings{
		home:               strings.TrimSpace(options["home"]),
		siteURL:            strings.TrimSpace(options["siteurl"]),
		permalinkStructure: strings.TrimSpace(options["permalink_structure"]),
		uploadPath:         strings.TrimSpace(options["upload_path"]),
		uploadURLPath:      strings.TrimSpace(options["upload_url_path"]),
		showOnFront:        strings.TrimSpace(options["show_on_front"]),
	}
	settings.pageOnFront, _ = strconv.ParseInt(strings.TrimSpace(options["page_on_front"]), 10, 64)
	if settings.home == "" {
		settings.home = settings.siteURL
	}
	if settings.siteURL == "" {
		settings.siteURL = settings.home
	}

	// export_wp names a site by its home address, so both sources key the same
	// objects.
	snapshot := DatabaseSnapshot{SiteURL: settings.home}
	usersByID := map[int64]wordpressUserRow{}
	for _, user := range users {
		usersByID[user.id] = user
		snapshot.document.authors = append(snapshot.document.authors, map[string]string{
			"author_id":           strconv.FormatInt(user.id, 10),
			"author_login":        user.login,
			"author_email":        strings.ToLower(strings.TrimSpace(user.email)),
			"author_display_name": user.displayName,
			"author_nicename":     user.nicename,
		})
	}

	slugByTermID := map[int64]string{}
	categories := map[int64]wordpressTermRow{}
	for _, term := range terms {
		if term.taxonomy == "category" {
			categories[term.id] = term
		}
		if _, ok := slugByTermID[term.id]; !ok {
			slugByTermID[term.id] = term.slug
		}
	}
	for _, term := range terms {
		parent := ""
		if term.parent != 0 {
			parent = slugByTermID[term.parent]
		}
		snapshot.document.terms = append(snapshot.document.terms, wxrTermDefinition{flat: map[string]string{
			"term_id":          strconv.FormatInt(term.id, 10),
			"term_taxonomy":    term.taxonomy,
			"term_slug":        term.slug,
			"term_name":        term.name,
			"term_description": term.description,
			"term_parent":      parent,
		}})
	}

	defaultCategoryID, _ := strconv.ParseInt(strings.TrimSpace(options["default_category"]), 10, 64)
	settings.defaultCategory = categories[defaultCategoryID].slug

	indexByPostID := map[int64]int{}
	rowByPostID := map[int64]wordpressPostRow{}
	for i, post := range posts {
		indexByPostID[post.id] = i
		rowByPostID[post.id] = post
		fields := map[string]string{
			"post_id":           strconv.FormatInt(post.id, 10),
			"post_author":       strconv.FormatInt(post.author, 10),
			"post_date":         mysqlDatetime(post.date),
			"post_date_gmt":     mysqlDatetime(post.dateGMT),
			"post_modified":     mysqlDatetime(post.modified),
			"post_modified_gmt": mysqlDatetime(post.modifiedGMT),
			"post_name":         post.name,
			"status":            post.status,
			"post_parent":       strconv.FormatInt(post.parent, 10),
			"menu_order":        strconv.FormatInt(post.menuOrder, 10),
			"post_type":         post.postType,
			"post_password":     post.password,
			"title":             post.title,
			"guid":              post.guid,
		}
		if user, ok := usersByID[post.author]; ok {
			fields["creator"] = user.login
		}
		snapshot.document.items = append(snapshot.document.items, wxrItem{
			fields:  fields,
			content: post.content,
			excerpt: post.excerpt,
			meta:    map[string]string{},
		})
	}

	for _, meta := range postmeta {
		index, ok := indexByPostID[meta.postID]
		if !ok || meta.key == "" {
			continue
		}
		if _, duplicate := snapshot.document.items[index].meta[meta.key]; !duplicate {
			snapshot.document.items[index].meta[meta.key] = meta.value
		}
	}
	categoryByPostID := map[int64]int64{}
	for _, relationship := range relationships {
		index, ok := indexByPostID[relationship.objectID]
		if !ok {
			continue
		}
		if relationship.taxonomy == "category" {
			if id, ok := categoryByPostID[relationship.objectID]; !ok || relationship.termID < id {
				categoryByPostID[relationship.objectID] = relationship.termID
			}
		}
		snapshot.document.items[index].terms = append(snapshot.document.items[index].terms, wxrTermRef{
			Domain:   relationship.taxonomy,
			Nicename: relationship.slug,
			Name:     relationship.name,
		})
	}
	for _, comment := range comments {
		index, ok := indexByPostID[comment.postID]
		if !ok {
			continue
		}
		snapshot.document.items[index].comments = append(snapshot.document.items[index].comments, strconv.FormatInt(comment.id, 10))
	}

	categoryPaths := map[int64]string{}
	if strings.Contains(settings.permalinkStructure, "%category%") {
		for postID, categoryID := range categoryByPostID {
			categoryPaths[postID] = wordpressCategoryPath(categories, categoryID)
		}
	}
	for i, post := range posts {
		item := &snapshot.document.items[i]
		item.fields["link"] = wordpressPostLink(settings, post, rowByPostID, usersByID, categoryPaths)
		if post.postType == "attachment" {
			item.fields["attachment_url"] = wordpressAttachmentFileURL(settings, post.guid, item.meta["_wp_attached_file"])
		}
	}
	return snapshot
}

func wordpressBaseURL(settings wordpressLinkSettings) string {
	return strings.TrimRight(settings.home, "/")
}

func wordpressPublicURL(base, path string) string {
	if base == "" {
		return path
	}
	if path == "" || path[0] != '/' {
		path = "/" + path
	}
	return strings.TrimRight(base, "/") + path
}

func wordpressPlainPostLink(base, postType string, id int64) string {
	if postType == "page" {
		return wordpressPublicURL(base, "/?page_id="+strconv.FormatInt(id, 10))
	}
	if postType == "attachment" {
		return wordpressPublicURL(base, "/?attachment_id="+strconv.FormatInt(id, 10))
	}
	return wordpressPublicURL(base, "/?p="+strconv.FormatInt(id, 10))
}

// wordpressCategoryPath returns what %category% stands for in a permalink: the
// category's slug after those of its parents.
func wordpressCategoryPath(categories map[int64]wordpressTermRow, id int64) string {
	parts := []string{}
	seen := map[int64]bool{}
	for !seen[id] && len(parts) < maxCategoryAncestry {
		category, ok := categories[id]
		if !ok {
			break
		}
		seen[id] = true
		parts = append(parts, category.slug)
		id = category.parent
	}
	slices.Reverse(parts)
	return strings.Join(parts, "/")
}

// wordpressPostLink returns the address get_permalink gives for a published
// post, page or attachment. A custom type's address is a guess, because its
// rewrite rules live in code and not in the database.
func wordpressPostLink(settings wordpressLinkSettings, post wordpressPostRow,
	posts map[int64]wordpressPostRow, users map[int64]wordpressUserRow, categoryPaths map[int64]string) string {
	base := wordpressBaseURL(settings)
	structure := settings.permalinkStructure
	plain := wordpressPlainPostLink(base, post.postType, post.id)
	slash := ""
	if strings.HasSuffix(structure, "/") {
		slash = "/"
	}
	if post.postType == "attachment" {
		if structure == "" {
			return plain
		}
		if post.parent == 0 {
			return wordpressPublicURL(base, "/"+post.name+slash)
		}
		parent, ok := posts[post.parent]
		if !ok || parent.postType == "attachment" {
			return plain
		}
		// The front page's files stay under its own slug.
		settings.pageOnFront = 0
		parentLink := wordpressPostLink(settings, parent, posts, users, categoryPaths)
		if strings.Contains(parentLink, "?") {
			return plain
		}
		name := post.name
		if strings.Contains(structure, "%category%") || wordpressNumericSlugPattern.MatchString(name) {
			name = "attachment/" + name
		}
		return strings.TrimRight(parentLink, "/") + "/" + name + slash
	}
	if post.postType == "page" && settings.showOnFront == "page" && settings.pageOnFront == post.id {
		return wordpressPublicURL(base, "/")
	}
	// nav_menu_item is not public, so WordPress itself falls back to the
	// plain address.
	if structure == "" || post.postType == "nav_menu_item" || (post.status != "publish" && post.status != "private") {
		return plain
	}
	if post.postType == "page" {
		parts := []string{post.name}
		seen := map[int64]bool{post.id: true}
		parentID := post.parent
		for parentID != 0 && len(parts) < maxCategoryAncestry {
			if seen[parentID] {
				break
			}
			seen[parentID] = true
			parent, ok := posts[parentID]
			if !ok || parent.postType != "page" {
				break
			}
			parts = append([]string{parent.name}, parts...)
			parentID = parent.parent
		}
		root := "/"
		if strings.HasPrefix(structure, "/index.php/") {
			root = "/index.php/"
		}
		return wordpressPublicURL(base, root+strings.Join(parts, "/")+slash)
	}
	if post.postType != "post" {
		return wordpressPublicURL(base, "/"+post.postType+"/"+post.name+slash)
	}
	author := ""
	if user, ok := users[post.author]; ok {
		author = user.nicename
		if author == "" {
			author = user.login
		}
	}
	if author == "" {
		author = strconv.FormatInt(post.author, 10)
	}
	category := categoryPaths[post.id]
	if category == "" {
		category = settings.defaultCategory
	}
	replacer := strings.NewReplacer(
		"%year%", post.date.Format("2006"),
		"%monthnum%", post.date.Format("01"),
		"%day%", post.date.Format("02"),
		"%hour%", post.date.Format("15"),
		"%minute%", post.date.Format("04"),
		"%second%", post.date.Format("05"),
		"%post_id%", strconv.FormatInt(post.id, 10),
		"%postname%", post.name,
		"%category%", category,
		"%author%", author,
	)
	return wordpressPublicURL(base, replacer.Replace(structure))
}

// wordpressAttachmentFileURL returns the address wp_get_attachment_url gives
// for a file. A site that moves its uploads in wp-config.php (WP_CONTENT_URL,
// UPLOADS) keeps no record of that in the database.
func wordpressAttachmentFileURL(settings wordpressLinkSettings, guid, attachedFile string) string {
	attachedFile = strings.TrimSpace(attachedFile)
	if attachedFile == "" {
		return strings.TrimSpace(guid)
	}
	if u, err := url.Parse(attachedFile); err == nil && u.IsAbs() && u.Host != "" {
		return attachedFile
	}
	serverPath := path.IsAbs(attachedFile)
	if wordpressWindowsPathPattern.MatchString(attachedFile) {
		serverPath = true
		attachedFile = strings.ReplaceAll(attachedFile, `\`, "/")
	}
	// Uploads from before WordPress 2.7 are stored with their server path.
	folder := strings.Trim(settings.uploadPath, "/")
	if _, file, ok := strings.Cut(attachedFile, "/"+folder+"/"); ok && folder != "" && serverPath {
		attachedFile = file
	} else if _, file, ok := strings.Cut(attachedFile, "wp-content/uploads/"); ok {
		attachedFile = file
	}
	uploads := strings.TrimRight(settings.uploadURLPath, "/")
	if uploads == "" {
		folder := settings.uploadPath
		if folder == "" || path.IsAbs(folder) {
			folder = "wp-content/uploads"
		}
		uploads = strings.TrimRight(settings.siteURL, "/") + "/" + folder
	} else if strings.HasPrefix(uploads, "//") {
		if u, err := url.Parse(settings.home); err == nil && u.Scheme != "" {
			uploads = u.Scheme + ":" + uploads
		}
	} else if strings.HasPrefix(uploads, "/") {
		if u, err := url.Parse(settings.home); err == nil && u.Scheme != "" && u.Host != "" {
			uploads = u.Scheme + "://" + u.Host + uploads
		}
	}
	return uploads + "/" + attachedFile
}
