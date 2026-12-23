package importer

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"

	"gocms/api/internal/logging"
)

var wordpressTablePrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

var (
	errWordPressDatabaseConnect = errors.New("could not connect to the WordPress database")
	errWordPressDatabaseRead    = errors.New("could not read the WordPress database")
	errWordPressDatabaseSchema  = errors.New("the database does not have the WordPress tables for this table prefix")
	errWordPressDatabaseSize    = errors.New("the WordPress database is too large or complex to scan")
)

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
func SnapshotWordPressDatabase(ctx context.Context, dsn logging.Secret, tablePrefix string) (DatabaseSnapshot, error) {
	tables, err := wordpressTableNames(tablePrefix)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	if strings.TrimSpace(string(dsn)) == "" {
		return DatabaseSnapshot{}, ValidationError{Msg: "WORDPRESS_DATABASE_URL is required", Field: "WORDPRESS_DATABASE_URL"}
	}
	cfg, err := mysql.ParseDSN(string(dsn))
	if err != nil {
		return DatabaseSnapshot{}, ValidationError{Msg: "WORDPRESS_DATABASE_URL is not a valid MySQL DSN", Field: "WORDPRESS_DATABASE_URL"}
	}
	cfg.ParseTime = true
	cfg.Logger = &mysql.NopLogger{}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = time.Minute
	}
	if cfg.WriteTimeout == 0 {
		cfg.WriteTimeout = time.Minute
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return DatabaseSnapshot{}, errWordPressDatabaseConnect
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return DatabaseSnapshot{}, wordpressDatabaseError(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY, WITH CONSISTENT SNAPSHOT"); err != nil {
		return DatabaseSnapshot{}, wordpressDatabaseError(err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	options, err := readWordPressOptions(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	users, err := readWordPressUsers(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	terms, err := readWordPressTerms(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	posts, err := readWordPressPosts(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	meta, err := readWordPressPostmeta(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	relationships, err := readWordPressRelationships(ctx, conn, tables)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	comments, err := readWordPressComments(ctx, conn, tables)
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

func readWordPressOptions(ctx context.Context, conn *sql.Conn, tables wordpressTables) (map[string]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT option_name, option_value FROM `+tables.options+`
		WHERE option_name IN (?, ?, ?, ?, ?, ?, ?, ?)`,
		"siteurl", "home", "permalink_structure", "upload_url_path", "show_on_front", "page_on_front", "category_base", "tag_base")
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
		out[name] = value
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressUsers(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressUserRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT ID, user_login, user_email, display_name, user_nicename
		FROM `+tables.users+` ORDER BY ID`)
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
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressTerms(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressTermRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT t.term_id, t.name, t.slug, tt.taxonomy, tt.description, tt.parent
		FROM `+tables.terms+` t
		JOIN `+tables.termTaxonomy+` tt ON tt.term_id = t.term_id
		ORDER BY t.term_id, tt.term_taxonomy_id`)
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
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressPosts(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressPostRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT ID, post_author, post_date, post_date_gmt, post_content,
			post_title, post_excerpt, post_status, post_password, post_name, post_parent, guid,
			menu_order, post_type, post_modified, post_modified_gmt, post_mime_type
		FROM `+tables.posts+`
		WHERE post_type <> ?
		ORDER BY ID`, "revision")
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
		out = append(out, row)
		if len(out) > maxWXRItems {
			return nil, errWordPressDatabaseSize
		}
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressPostmeta(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressPostmetaRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT pm.post_id, pm.meta_key, pm.meta_value
		FROM `+tables.postmeta+` pm
		JOIN `+tables.posts+` p ON p.ID = pm.post_id
		WHERE p.post_type <> ?
		ORDER BY pm.post_id, pm.meta_id`, "revision")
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
		out = append(out, row)
		if len(out) > maxWXRElements {
			return nil, errWordPressDatabaseSize
		}
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressRelationships(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressRelationshipRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT tr.object_id, tt.taxonomy, t.name, t.slug
		FROM `+tables.termRelationships+` tr
		JOIN `+tables.termTaxonomy+` tt ON tt.term_taxonomy_id = tr.term_taxonomy_id
		JOIN `+tables.terms+` t ON t.term_id = tt.term_id
		ORDER BY tr.object_id, tr.term_order, tt.term_taxonomy_id`)
	if err != nil {
		return nil, wordpressRowsError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []wordpressRelationshipRow{}
	for rows.Next() {
		var row wordpressRelationshipRow
		if err := rows.Scan(&row.objectID, &row.taxonomy, &row.name, &row.slug); err != nil {
			return nil, wordpressRowsError(err)
		}
		out = append(out, row)
	}
	return out, wordpressRowsError(rows.Err())
}

func readWordPressComments(ctx context.Context, conn *sql.Conn, tables wordpressTables) ([]wordpressCommentRow, error) {
	rows, err := conn.QueryContext(ctx, `SELECT comment_ID, comment_post_ID
		FROM `+tables.comments+` ORDER BY comment_ID`)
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
		out = append(out, row)
		if len(out) > maxWXRElements {
			return nil, errWordPressDatabaseSize
		}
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

	snapshot := DatabaseSnapshot{SiteURL: settings.siteURL}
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
	for _, term := range terms {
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
	for _, relationship := range relationships {
		index, ok := indexByPostID[relationship.objectID]
		if !ok {
			continue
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
		snapshot.document.items[index].comments = append(snapshot.document.items[index].comments, map[string]string{
			"comment_id": strconv.FormatInt(comment.id, 10),
		})
	}

	for i, post := range posts {
		item := &snapshot.document.items[i]
		item.fields["link"] = wordpressPostLink(settings, post, rowByPostID, usersByID, item.terms)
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

func wordpressPostLink(settings wordpressLinkSettings, post wordpressPostRow,
	posts map[int64]wordpressPostRow, users map[int64]wordpressUserRow, refs []wxrTermRef) string {
	base := wordpressBaseURL(settings)
	pretty := settings.permalinkStructure != ""
	if post.postType == "attachment" {
		if !pretty {
			return wordpressPlainPostLink(base, post.postType, post.id)
		}
		parent, ok := posts[post.parent]
		if ok && (parent.postType == "post" || parent.postType == "page") {
			parentLink := wordpressPostLink(settings, parent, posts, users, nil)
			if u, err := url.Parse(parentLink); err == nil && u.RawQuery == "" {
				return strings.TrimRight(parentLink, "/") + "/" + post.name + "/"
			}
		}
		return wordpressPublicURL(base, "/"+post.name+"/")
	}
	if post.postType == "page" {
		if !pretty || (post.status != "publish" && post.status != "private" && post.status != "future") {
			return wordpressPlainPostLink(base, post.postType, post.id)
		}
		if settings.showOnFront == "page" && settings.pageOnFront == post.id {
			return wordpressPublicURL(base, "/")
		}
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
		return wordpressPublicURL(base, "/"+strings.Join(parts, "/")+"/")
	}
	if post.postType != "post" {
		// nav_menu_item is not public, so WordPress itself falls back to the
		// plain address; a public custom type gets its rewrite-shape guess.
		if post.postType == "nav_menu_item" {
			return wordpressPlainPostLink(base, post.postType, post.id)
		}
		return wordpressPublicURL(base, "/"+post.postType+"/"+post.name+"/")
	}
	if !pretty || (post.status != "publish" && post.status != "private" && post.status != "future") {
		return wordpressPlainPostLink(base, post.postType, post.id)
	}
	structure := settings.permalinkStructure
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
	category := "uncategorized"
	for _, ref := range refs {
		if ref.Domain == "category" && ref.Nicename != "" {
			category = ref.Nicename
			break
		}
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

func wordpressAttachmentFileURL(settings wordpressLinkSettings, guid, attachedFile string) string {
	attachedFile = strings.TrimSpace(attachedFile)
	if attachedFile == "" {
		return strings.TrimSpace(guid)
	}
	if u, err := url.Parse(attachedFile); err == nil && u.IsAbs() {
		return attachedFile
	}
	base := strings.TrimRight(settings.home, "/")
	if strings.HasPrefix(attachedFile, "/") {
		if u, err := url.Parse(base); err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host + attachedFile
		}
		return attachedFile
	}
	uploads := strings.TrimRight(settings.uploadURLPath, "/")
	if uploads == "" {
		uploads = base + "/wp-content/uploads"
	} else if strings.HasPrefix(uploads, "/") {
		if u, err := url.Parse(base); err == nil && u.Scheme != "" && u.Host != "" {
			uploads = u.Scheme + "://" + u.Host + uploads
		}
	}
	return uploads + "/" + attachedFile
}
