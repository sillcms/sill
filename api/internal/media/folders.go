package media

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

var (
	ErrFolderNotFound = db.NotFound("folder not found")
	ErrFolderNotEmpty = db.Conflict("folder is not empty")
	ErrFolderExists   = db.Conflict("a folder with this name already exists here")
)

const (
	maxFolderNameRunes = 100
	maxFilenameRunes   = 100
	// MaxMoveIDs caps one bulk move, like the admin list page size.
	MaxMoveIDs = 100
	// maxListTypes caps ListFilter.MIME: each type is one more pattern to match
	// against every file.
	maxListTypes = 50
)

// listType is a file type or family as a media field declares it.
var listType = regexp.MustCompile(`^[a-z]+/(\*|[a-z0-9][a-z0-9.+-]*)$`)

// Folder is one media library folder with the counts the library needs for its
// folder tiles and empty states. Counts cover direct children only.
type Folder struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	ParentID    *uuid.UUID `json:"parent_id"`
	FileCount   int64      `json:"file_count"`
	FolderCount int64      `json:"folder_count"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// FolderRef names one folder in a breadcrumb.
type FolderRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// FolderDetail is a folder with its path from the library root, the folder
// itself last.
type FolderDetail struct {
	Folder
	Breadcrumb []FolderRef `json:"breadcrumb"`
}

// FolderInput creates a folder. ParentID nil creates it at the library root.
type FolderInput struct {
	Name     string     `json:"name"`
	ParentID *uuid.UUID `json:"parent_id"`
}

// FolderPatch renames or moves a folder. SetParent tells a move to the root
// (ParentID nil) from leaving the parent unchanged.
type FolderPatch struct {
	Name      *string
	SetParent bool
	ParentID  *uuid.UUID
}

// ListFilter selects media for the admin library. With InFolder false every
// live file is listed; with InFolder true only the files directly in FolderID,
// or at the root when FolderID is nil. A non-empty Q matches as in Search.
type ListFilter struct {
	InFolder bool
	FolderID *uuid.UUID
	Lang     string
	Q        string
	// Kind is "image", "document" (every file that is not an image) or "" for
	// both.
	Kind string
	// MIME keeps only files of these types, each a full type ("image/png") or a
	// family ("image/*"), as a media field allows them. Empty keeps all.
	MIME []string
	// MissingAlt keeps only images whose alt text in Lang is empty.
	MissingAlt bool
	// Unused keeps only files that no entry, draft or theme uses.
	Unused bool
	// Sort is "newest" (the default when empty), "oldest", "name" or "size".
	Sort   string
	Limit  int
	Offset int
	// After lists the files behind this one, as Page.NextCursor names it. It
	// needs the order newest and no Offset.
	After *db.Cursor
}

// newestFirst reports the order that lists by cursor: no change to a file moves
// it there.
func (f ListFilter) newestFirst() bool { return f.Sort == "" || f.Sort == "newest" }

// listOrder maps ListFilter.Sort to its ORDER BY clause. Only these fixed
// strings reach the SQL.
var listOrder = map[string]string{
	"":       `m.created_at DESC,m.id DESC`,
	"newest": `m.created_at DESC,m.id DESC`,
	"oldest": `m.created_at,m.id`,
	"name":   `lower(m.filename),m.filename,m.id`,
	"size":   `m.size DESC,m.id`,
}

// ListItem is a file in the library list with the number of entries and theme
// options that use it, counting an entry once however many places in it show
// the file.
type ListItem struct {
	Item
	UseCount int `json:"use_count"`
}

// Page is one page of media with totals for the whole filtered set.
type Page struct {
	Items      []ListItem `json:"data"`
	Total      int64      `json:"total"`
	TotalBytes int64      `json:"total_bytes"`
	// NextCursor and Remaining are the ListFilter.After of the next page and how
	// many files follow this one. Both are set only in the order newest, and only
	// when files follow.
	NextCursor *db.Cursor `json:"next_cursor,omitempty"`
	Remaining  int64      `json:"remaining,omitempty"`
}

// Detail is one file with the uploader's name for the file detail panel.
type Detail struct {
	Item
	UploadedByName *string `json:"uploaded_by_name"`
}

// cleanFilename turns an uploaded name into a lowercase, hyphenated slug with
// the extension of the sniffed type, so "Winter Soup (1).JPG" becomes
// "winter-soup-1.jpg". Letters outside ASCII are kept. Storage keys are built
// from the media id, so equal names never collide.
func cleanFilename(name, ext string) string {
	base := filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	base = strings.TrimSuffix(base, filepath.Ext(base))
	var b strings.Builder
	hyphen := false
	runes := 0
	for _, r := range strings.ToLower(base) {
		if runes >= maxFilenameRunes {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			runes++
			hyphen = false
			continue
		}
		if b.Len() > 0 && !hyphen {
			b.WriteByte('-')
			runes++
			hyphen = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" {
		slug = "file"
	}
	return slug + ext
}

func mapFolderErr(err error) error {
	if db.IsForeignKeyViolation(err) && db.Constraint(err) == "media_folder_id_fkey" {
		return ValidationError{Msg: "folder not found", Field: "folder_id"}
	}
	return err
}

func validateFolderName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ValidationError{Msg: "name is required", Field: "name"}
	}
	if !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ValidationError{Msg: "name is not a valid folder name", Field: "name"}
	}
	if utf8.RuneCountInString(name) > maxFolderNameRunes {
		return "", ValidationError{Msg: "name is too long", Field: "name"}
	}
	return name, nil
}

func mapFolderWriteErr(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrFolderExists
	case db.IsForeignKeyViolation(err) && db.Constraint(err) == "media_folders_parent_id_fkey":
		return ValidationError{Msg: "parent folder not found", Field: "parent_id"}
	}
	return err
}

const folderColumns = `f.id,f.name,f.parent_id,f.created_at,f.updated_at,
	(SELECT count(*) FROM media m WHERE m.folder_id=f.id AND m.status='live'),
	(SELECT count(*) FROM media_folders c WHERE c.parent_id=f.id)`

func scanFolder(row scanner, f *Folder) error {
	return row.Scan(&f.ID, &f.Name, &f.ParentID, &f.CreatedAt, &f.UpdatedAt, &f.FileCount, &f.FolderCount)
}

// ListFolders returns the folders directly under parentID, or at the root when
// parentID is nil, ordered by name, with the total number of such folders.
func (s *Store) ListFolders(ctx context.Context, parentID *uuid.UUID, limit, offset int) ([]Folder, int64, error) {
	var total int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM media_folders
		WHERE ($1::uuid IS NULL AND parent_id IS NULL) OR parent_id=$1`, parentID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+folderColumns+` FROM media_folders f
		WHERE ($1::uuid IS NULL AND f.parent_id IS NULL) OR f.parent_id=$1
		ORDER BY lower(f.name),f.id LIMIT $2 OFFSET $3`, parentID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := []Folder{}
	for rows.Next() {
		var f Folder
		if err := scanFolder(rows, &f); err != nil {
			return nil, 0, err
		}
		list = append(list, f)
	}
	return list, total, rows.Err()
}

// GetFolder returns one folder with its breadcrumb.
func (s *Store) GetFolder(ctx context.Context, id uuid.UUID) (FolderDetail, error) {
	var d FolderDetail
	err := scanFolder(s.pool.QueryRow(ctx, `SELECT `+folderColumns+` FROM media_folders f WHERE f.id=$1`, id), &d.Folder)
	if errors.Is(err, pgx.ErrNoRows) {
		return FolderDetail{}, ErrFolderNotFound
	}
	if err != nil {
		return FolderDetail{}, err
	}
	rows, err := s.pool.Query(ctx, `WITH RECURSIVE path AS (
			SELECT id,name,parent_id,0 AS depth FROM media_folders WHERE id=$1
			UNION ALL
			SELECT p.id,p.name,p.parent_id,path.depth+1 FROM media_folders p JOIN path ON p.id=path.parent_id
		)
		SELECT id,name FROM path ORDER BY depth DESC`, id)
	if err != nil {
		return FolderDetail{}, err
	}
	d.Breadcrumb, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FolderRef])
	if err != nil {
		return FolderDetail{}, err
	}
	return d, nil
}

// CreateFolder adds a folder. Folder names are unique among siblings, ignoring
// case.
func (s *Store) CreateFolder(ctx context.Context, in FolderInput) (FolderDetail, error) {
	name, err := validateFolderName(in.Name)
	if err != nil {
		return FolderDetail{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return FolderDetail{}, err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO media_folders (id,name,parent_id) VALUES ($1,$2,$3)`, id, name, in.ParentID); err != nil {
		return FolderDetail{}, mapFolderWriteErr(err)
	}
	return s.GetFolder(ctx, id)
}

// UpdateFolder renames a folder or moves it under another parent. A folder
// cannot move into itself or one of its descendants.
func (s *Store) UpdateFolder(ctx context.Context, id uuid.UUID, p FolderPatch) (FolderDetail, error) {
	if p.Name == nil && !p.SetParent {
		return FolderDetail{}, ValidationError{Msg: "name or parent_id is required"}
	}
	var name *string
	if p.Name != nil {
		n, err := validateFolderName(*p.Name)
		if err != nil {
			return FolderDetail{}, err
		}
		name = &n
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if p.SetParent && p.ParentID != nil {
			// Two concurrent moves could each pass the cycle check and together
			// form a loop, so folder moves take turns.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('media_folders.move'))`); err != nil {
				return err
			}
			var cycle bool
			err := tx.QueryRow(ctx, `WITH RECURSIVE up AS (
					SELECT id,parent_id FROM media_folders WHERE id=$1
					UNION ALL
					SELECT f.id,f.parent_id FROM media_folders f JOIN up ON f.id=up.parent_id
				)
				SELECT EXISTS (SELECT 1 FROM up WHERE id=$2)`, *p.ParentID, id).Scan(&cycle)
			if err != nil {
				return err
			}
			if cycle {
				return ValidationError{Msg: "a folder cannot move into itself or its subfolders", Field: "parent_id"}
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE media_folders SET name=COALESCE($2,name),
			parent_id=CASE WHEN $3 THEN $4 ELSE parent_id END,updated_at=now() WHERE id=$1`, id, name, p.SetParent, p.ParentID)
		if err != nil {
			return mapFolderWriteErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrFolderNotFound
		}
		return nil
	})
	if err != nil {
		return FolderDetail{}, err
	}
	return s.GetFolder(ctx, id)
}

// DeleteFolder removes a folder that holds no files and no subfolders.
// Pending signed uploads count as files, so their completion cannot land in a
// deleted folder.
func (s *Store) DeleteFolder(ctx context.Context, id uuid.UUID) (Folder, error) {
	deleted := Folder{ID: id}
	err := s.pool.QueryRow(ctx, `DELETE FROM media_folders WHERE id=$1 RETURNING name`, id).Scan(&deleted.Name)
	if db.IsForeignKeyViolation(err) {
		return Folder{}, ErrFolderNotEmpty
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Folder{}, ErrFolderNotFound
	}
	return deleted, err
}

// Move puts the given live files into folderID, or at the root when folderID
// is nil. Every file must exist and be manageable by user, or nothing moves.
// Folders are admin-only organization, so a move does not change the public
// site.
func (s *Store) Move(ctx context.Context, ids []uuid.UUID, folderID *uuid.UUID, user *auth.User) error {
	if len(ids) == 0 {
		return ValidationError{Msg: "ids is required", Field: "ids"}
	}
	if len(ids) > MaxMoveIDs {
		return ValidationError{Msg: "too many ids", Field: "ids"}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return moveTx(ctx, tx, ids, folderID, user)
	})
}

func moveTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, folderID *uuid.UUID, user *auth.User) error {
	// Locking in id order keeps overlapping bulk moves from deadlocking.
	rows, err := tx.Query(ctx, `SELECT uploaded_by FROM media WHERE id = ANY($1) AND status='live' ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return err
	}
	owners, err := pgx.CollectRows(rows, pgx.RowTo[*uuid.UUID])
	if err != nil {
		return err
	}
	if len(owners) != countUnique(ids) {
		return ErrNotFound
	}
	for _, owner := range owners {
		if !canManage(user, owner) {
			return ErrForbidden
		}
	}
	_, err = tx.Exec(ctx, `UPDATE media SET folder_id=$2 WHERE id = ANY($1)`, ids, folderID)
	return mapFolderErr(err)
}

// Patch is a change to a file's default-language text, its folder, its focal
// point, or any of them.
// SetFolder tells a move to the root (FolderID nil) from leaving the folder
// unchanged.
type Patch struct {
	Alt       *string
	Caption   *string
	SetFolder bool
	FolderID  *uuid.UUID
	// Focal sets the focal point when Focal.Set; a nil Point resets it.
	Focal OptionalFocal
}

// Update applies p in one transaction, so a rejected folder leaves the text
// unchanged too.
func (s *Store) Update(ctx context.Context, id uuid.UUID, p Patch, user *auth.User) (Item, error) {
	if p.Alt == nil && p.Caption == nil && !p.SetFolder && !p.Focal.Set {
		return Item{}, ValidationError{Msg: "alt, caption, folder_id or focal_point is required"}
	}
	if err := validateFocal(p.Focal); err != nil {
		return Item{}, err
	}
	current, err := s.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !canManage(user, current.UploadedBy) {
		return Item{}, ErrForbidden
	}
	changeText := p.Alt != nil || p.Caption != nil
	if p.Alt != nil {
		if alt := strings.TrimSpace(*p.Alt); alt != current.Alt {
			if err := validateAlt(alt); err != nil {
				return Item{}, err
			}
			current.Alt = alt
		}
	}
	if p.Caption != nil {
		if caption := strings.TrimSpace(*p.Caption); caption != current.Caption {
			if err := validateCaption(caption); err != nil {
				return Item{}, err
			}
			current.Caption = caption
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if p.SetFolder {
			if err := moveTx(ctx, tx, []uuid.UUID{id}, p.FolderID, user); err != nil {
				return err
			}
		}
		if p.Focal.Set {
			var x, y *float64
			if p.Focal.Point != nil {
				x, y = &p.Focal.Point.X, &p.Focal.Point.Y
			}
			if _, err := tx.Exec(ctx, `UPDATE media SET focal_x=$2,focal_y=$3 WHERE id=$1`, id, x, y); err != nil {
				return err
			}
			current.FocalX, current.FocalY = x, y
		}
		if changeText {
			if _, err := tx.Exec(ctx, `UPDATE media SET alt=$2,caption=$3 WHERE id=$1`, id, current.Alt, current.Caption); err != nil {
				return err
			}
		}
		if !changeText && !p.Focal.Set {
			return nil
		}
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()},
			mediaChange(ctx, user, "Edited file '"+current.Filename+"'"))
	})
	if err != nil {
		return Item{}, err
	}
	if p.SetFolder {
		current.FolderID = p.FolderID
	}
	return current, nil
}

func countUnique(ids []uuid.UUID) int {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		seen[id] = struct{}{}
	}
	return len(seen)
}

// ListPage returns one page of the admin library with alt text and captions
// resolved for f.Lang, and the count and byte total of every file that matches
// f.
func (s *Store) ListPage(ctx context.Context, f ListFilter) (Page, error) {
	if err := checkQuery(f.Q); err != nil {
		return Page{}, err
	}
	pattern := ""
	if f.Q != "" {
		pattern = "%" + likeEscaper.Replace(f.Q) + "%"
	}
	lang, isDefault := "", true
	if f.Lang != "" {
		var err error
		if lang, isDefault, err = s.language(ctx, f.Lang); err != nil {
			return Page{}, err
		}
	}
	switch f.Kind {
	case "", "image", "document":
	default:
		return Page{}, ValidationError{Msg: "type must be image or document", Field: "type"}
	}
	if len(f.MIME) > maxListTypes {
		return Page{}, ValidationError{Msg: fmt.Sprintf("mime takes at most %d types", maxListTypes), Field: "mime"}
	}
	for _, m := range f.MIME {
		if !listType.MatchString(m) {
			return Page{}, ValidationError{Msg: "mime takes types such as application/pdf and families such as image/*", Field: "mime"}
		}
	}
	order, ok := listOrder[f.Sort]
	if !ok {
		return Page{}, ValidationError{Msg: "sort must be newest, oldest, name or size", Field: "sort"}
	}
	if f.After != nil && (!f.newestFirst() || f.Offset != 0) {
		return Page{}, ValidationError{Msg: "cursor needs sort=newest and no offset", Field: "cursor"}
	}
	const from = `FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$3 AND NOT $4
		WHERE m.status='live' AND (NOT $1 OR ($2::uuid IS NULL AND m.folder_id IS NULL) OR m.folder_id=$2)
		AND ($5='' OR m.filename ILIKE $5 OR COALESCE(mt.alt,m.alt) ILIKE $5 OR COALESCE(mt.caption,m.caption) ILIKE $5)
		AND ($6='' OR ($6='image')=(m.mime LIKE 'image/%'))
		AND (NOT $7 OR (m.mime LIKE 'image/%' AND COALESCE(mt.alt,m.alt)=''))
		AND (NOT $8 OR NOT (EXISTS (SELECT 1 FROM media_references r WHERE r.media_id=m.id) OR EXISTS (SELECT 1 FROM theme_options o WHERE o.media_id=m.id) OR EXISTS (SELECT 1 FROM site_settings ss WHERE ss.site_icon_id=m.id OR ss.seo_share_image_id=m.id)))
		AND (cardinality($9::text[])=0 OR m.mime LIKE ANY($9))`
	mimes := make([]string, len(f.MIME))
	for i, m := range f.MIME {
		family, all := strings.CutSuffix(m, "*")
		mimes[i] = likeEscaper.Replace(family)
		if all {
			mimes[i] += "%"
		}
	}
	const after = ` AND ($10::timestamptz IS NULL OR (m.created_at,m.id) < ($10,$11::uuid))`
	filter := []any{f.InFolder, f.FolderID, lang, isDefault, pattern, f.Kind, f.MissingAlt, f.Unused, mimes}
	page := Page{}
	// The count and the page see different moments, so only a row past the page
	// says that more are left.
	limit := f.Limit
	if f.newestFirst() {
		limit++
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*),COALESCE(sum(m.size),0)::bigint `+from, filter...).Scan(&page.Total, &page.TotalBytes); err != nil {
		return Page{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT m.id,m.storage_key,m.filename,m.mime,m.size,m.width,m.height,
		COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),m.sha256,m.uploaded_by,m.created_at,m.folder_id,m.focal_x,m.focal_y
		`+from+after+` ORDER BY `+order+` LIMIT $12 OFFSET $13`,
		append(append(slices.Clone(filter), f.After.Args()...), limit, f.Offset)...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	items, err := scanRows(rows)
	if err != nil {
		return Page{}, err
	}
	more := f.newestFirst() && len(items) > f.Limit
	if more {
		items = items[:f.Limit]
	}
	if page.Items, err = s.withUseCounts(ctx, items); err != nil {
		return Page{}, err
	}
	if !more || len(items) == 0 {
		return page, nil
	}
	next := &db.Cursor{At: items[len(items)-1].CreatedAt, ID: items[len(items)-1].ID}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) `+from+after, append(filter, next.Args()...)...).Scan(&page.Remaining); err != nil {
		return Page{}, err
	}
	if page.Remaining > 0 {
		page.NextCursor = next
	}
	return page, nil
}

// withUseCounts adds each file's use count in one grouped query.
func (s *Store) withUseCounts(ctx context.Context, items []Item) ([]ListItem, error) {
	out := make([]ListItem, len(items))
	ids := make([]uuid.UUID, len(items))
	index := make(map[uuid.UUID]int, len(items))
	for i, it := range items {
		out[i].Item = it
		ids[i] = it.ID
		index[it.ID] = i
	}
	if len(items) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT media_id,sum(n)::int FROM (
			SELECT media_id,count(DISTINCT entry_id) AS n FROM media_references WHERE media_id=ANY($1) GROUP BY media_id
			UNION ALL SELECT media_id,count(*) FROM theme_options WHERE media_id=ANY($1) GROUP BY media_id
			UNION ALL SELECT seo_share_image_id,count(*) FROM site_settings WHERE seo_share_image_id=ANY($1) GROUP BY seo_share_image_id
			UNION ALL SELECT site_icon_id,count(*) FROM site_settings WHERE site_icon_id=ANY($1) GROUP BY site_icon_id) u
		GROUP BY media_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[index[id]].UseCount = n
	}
	return out, rows.Err()
}

// GetDetail returns one file with its uploader's display name, or account name
// when no display name is set.
func (s *Store) GetDetail(ctx context.Context, id uuid.UUID) (Detail, error) {
	var d Detail
	err := s.pool.QueryRow(ctx, `SELECT m.id,m.storage_key,m.filename,m.mime,m.size,m.width,m.height,m.alt,m.caption,m.sha256,m.uploaded_by,m.created_at,m.folder_id,m.focal_x,m.focal_y,
			COALESCE(NULLIF(u.display_name,''),u.name)
		FROM media m LEFT JOIN users u ON u.id=m.uploaded_by WHERE m.id=$1 AND m.status='live'`, id).
		Scan(&d.ID, &d.StorageKey, &d.Filename, &d.MIME, &d.Size, &d.Width, &d.Height, &d.Alt, &d.Caption, &d.SHA256, &d.UploadedBy, &d.CreatedAt, &d.FolderID, &d.FocalX, &d.FocalY, &d.UploadedByName)
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, ErrNotFound
	}
	if err != nil {
		return Detail{}, err
	}
	d.URL = "/media/" + d.StorageKey
	return d, nil
}
