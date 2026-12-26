// Package media manages uploaded media metadata and storage objects.
package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
)

var ErrNotFound = db.NotFound("media not found")
var ErrForbidden = errors.New("forbidden")

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Item struct {
	ID         uuid.UUID  `json:"id"`
	StorageKey string     `json:"-"`
	Filename   string     `json:"filename"`
	MIME       string     `json:"mime"`
	Size       int64      `json:"size"`
	Width      *int       `json:"width"`
	Height     *int       `json:"height"`
	Alt        string     `json:"alt"`
	Caption    string     `json:"caption"`
	SHA256     string     `json:"sha256"`
	UploadedBy *uuid.UUID `json:"uploaded_by"`
	CreatedAt  time.Time  `json:"created_at"`
	FolderID   *uuid.UUID `json:"folder_id"`
	// FocalX and FocalY are the point kept in view when an image is cropped,
	// from 0 to 1 across and down; both nil means the centre.
	FocalX *float64 `json:"focal_x"`
	FocalY *float64 `json:"focal_y"`
	URL    string   `json:"url"`
}

// Text is the effective alt text and caption for one language. The fallback
// flags mark values that come from the default language rather than a saved
// translation for Lang.
type Text struct {
	Lang            string `json:"lang"`
	Alt             string `json:"alt"`
	Caption         string `json:"caption"`
	AltFallback     bool   `json:"alt_fallback"`
	CaptionFallback bool   `json:"caption_fallback"`
	// Blurhash and DominantColor are set only by TextsForStorageKeys, for
	// public image blocks; they are empty when the file has none.
	Blurhash      string `json:"-"`
	DominantColor string `json:"-"`
	// FocalX and FocalY are set only by TextsForStorageKeys, like Blurhash.
	FocalX *float64 `json:"-"`
	FocalY *float64 `json:"-"`
	// Width and Height are set only by TextsForStorageKeys; zero when the
	// file's dimensions are unknown.
	Width  int `json:"-"`
	Height int `json:"-"`
	// Version is the first 8 hex characters of the file's sha256, set only by
	// TextsForStorageKeys.
	Version string `json:"-"`
}

type Store struct {
	pool   *pgxpool.Pool
	driver storage.Driver
	notify deploy.PublicChangeNotifier
	jobs   JobInserter
}

func NewStore(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier, jobs JobInserter) *Store {
	return &Store{pool: pool, driver: driver, notify: deploy.RequireNotifier(notify), jobs: jobs}
}

const (
	maxAltRunes     = 1000
	maxCaptionRunes = 2000
)

func validateAlt(alt string) error {
	if !utf8.ValidString(alt) || strings.ContainsRune(alt, 0) {
		return ValidationError{Msg: "alt is not valid text", Field: "alt"}
	}
	if utf8.RuneCountInString(alt) > maxAltRunes {
		return ValidationError{Msg: "alt is too long", Field: "alt"}
	}
	return nil
}

func validateCaption(caption string) error {
	if !utf8.ValidString(caption) || strings.ContainsRune(caption, 0) {
		return ValidationError{Msg: "caption is not valid text", Field: "caption"}
	}
	if utf8.RuneCountInString(caption) > maxCaptionRunes {
		return ValidationError{Msg: "caption is too long", Field: "caption"}
	}
	return nil
}

func validateText(alt, caption string) error {
	if err := validateAlt(alt); err != nil {
		return err
	}
	return validateCaption(caption)
}

var allowed = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif",
	"image/webp": ".webp", "image/avif": ".avif", "application/pdf": ".pdf",
}

// FileTagPrefix starts the "media-file:<storage key>" tag Delete publishes
// beside media:<id>. No response carries it. The publish runs after the row,
// and with it the key, is gone, so a CDN that purges by URL learns the deleted
// file's URLs from this tag; a CDN that purges by tag is never sent it.
const FileTagPrefix = "media-file:"

// FileVersionTagPrefix starts the "media-file-version:<version>:<storage key>"
// tag Delete and Replace publish beside media-file:<key>. The version is the
// first 8 hex characters of the sha256 of the file that was removed or
// replaced, which the site put in the /_image/ URLs it linked, so a CDN that
// purges by URL can drop those copies. No response carries it.
const FileVersionTagPrefix = "media-file-version:"

// fileVersionTag returns the FileVersionTagPrefix tag for a file's version, or
// "" when the version is empty.
func fileVersionTag(version, key string) string {
	if version == "" {
		return ""
	}
	return FileVersionTagPrefix + version + ":" + key
}

// fileVersion is the part of a file's sha256 that its image addresses carry.
func fileVersion(sum string) string { return sum[:min(8, len(sum))] }

// fileTags returns the tags a delete or replace of a file publishes.
func fileTags(id uuid.UUID, key, version string) []string {
	tags := []string{"media:" + id.String(), FileTagPrefix + key}
	if tag := fileVersionTag(version, key); tag != "" {
		tags = append(tags, tag)
	}
	return tags
}

func storageKey(id uuid.UUID, at time.Time, ext string) string {
	return fmt.Sprintf("%04d/%02d/%s%s", at.Year(), at.Month(), id, ext)
}

// Create stores an upload in folderID, or at the library root when folderID is
// nil.
func (s *Store) Create(ctx context.Context, filename, alt, caption string, folderID *uuid.UUID, r io.Reader, max int64, user *auth.User) (Item, error) {
	id, err := db.NewID()
	if err != nil {
		return Item{}, err
	}
	var uploadedBy *uuid.UUID
	if user != nil {
		uploadedBy = &user.ID
	}
	return s.create(ctx, id, filename, alt, caption, folderID, r, max, uploadedBy)
}

// CreateWithID stores an upload under the caller's id. Import callers use a
// stable id so a retry can recognize the row a crashed attempt committed.
func (s *Store) CreateWithID(ctx context.Context, id uuid.UUID, filename, alt, caption string, folderID *uuid.UUID, r io.Reader, max int64, uploadedBy *uuid.UUID) (Item, error) {
	if id == uuid.Nil {
		return Item{}, ValidationError{Msg: "id is required", Field: "id"}
	}
	return s.create(ctx, id, filename, alt, caption, folderID, r, max, uploadedBy)
}

func (s *Store) create(ctx context.Context, id uuid.UUID, filename, alt, caption string, folderID *uuid.UUID, r io.Reader, max int64, uploadedBy *uuid.UUID) (Item, error) {
	alt = strings.TrimSpace(alt)
	caption = strings.TrimSpace(caption)
	if err := validateText(alt, caption); err != nil {
		return Item{}, err
	}
	upload, err := PrepareUpload(r, max)
	if err != nil {
		return Item{}, err
	}
	mime := upload.MIME
	ext := allowed[mime]
	now := time.Now().UTC()
	attempt, err := db.NewID()
	if err != nil {
		return Item{}, err
	}
	key := attemptKey(id, attempt, now, ext)
	width, height := upload.Width, upload.Height
	if err := s.driver.Put(ctx, key, bytes.NewReader(upload.Data), upload.Size, mime); err != nil {
		return Item{}, err
	}
	item := Item{ID: id, StorageKey: key, Filename: cleanFilename(filename, ext), MIME: mime, Size: upload.Size, Width: width, Height: height, Alt: alt, Caption: caption, SHA256: upload.SHA256, UploadedBy: uploadedBy, CreatedAt: now, FolderID: folderID}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO media (id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,blurhash,dominant_color) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NULLIF($14,''),NULLIF($15,'')) RETURNING created_at`, item.ID, key, item.Filename, mime, item.Size, width, height, item.Alt, item.Caption, item.SHA256, uploadedBy, now, folderID, upload.Blurhash, upload.DominantColor).Scan(&item.CreatedAt)
		if err != nil {
			return mapFolderErr(err)
		}
		// item.Filename is the cleaned name, never the client's multipart name.
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()},
			mediaChangeBy(ctx, uploadedBy, "Uploaded file '"+item.Filename+"'"))
	})
	if err != nil {
		_ = s.driver.Delete(ctx, key)
		return Item{}, err
	}
	item.URL = "/media/" + key
	return item, nil
}

func (s *Store) List(ctx context.Context, limit, offset int) ([]Item, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y FROM media WHERE status='live' ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRows(rows)
}

// ListLocalized returns live media with alt text and captions resolved for
// lang, falling back to the default-language values kept on media.
func (s *Store) ListLocalized(ctx context.Context, limit, offset int, lang string) ([]Item, error) {
	lang, isDefault, err := s.language(ctx, lang)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT m.id,m.storage_key,m.filename,m.mime,m.size,m.width,m.height,
		COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),m.sha256,m.uploaded_by,m.created_at,m.folder_id,m.focal_x,m.focal_y
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$3 AND NOT $4
		WHERE m.status='live' ORDER BY m.created_at DESC,m.id DESC LIMIT $1 OFFSET $2`, limit, offset, lang, isDefault)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRows(rows)
}

func scanRows(rows pgx.Rows) ([]Item, error) {
	items := []Item{}
	for rows.Next() {
		var m Item
		if err := scan(rows, &m); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Item, error) {
	var m Item
	err := scan(s.pool.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y FROM media WHERE id=$1`, id), &m)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	return m, err
}

// GetText returns the effective alt text and caption for lang.
func (s *Store) GetText(ctx context.Context, id uuid.UUID, lang string) (Text, error) {
	lang, isDefault, err := s.language(ctx, lang)
	if err != nil {
		return Text{}, err
	}
	text := Text{Lang: lang}
	var missingTranslation bool
	err = s.pool.QueryRow(ctx, `SELECT COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),mt.media_id IS NULL
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$2 AND NOT $3
		WHERE m.id=$1`, id, lang, isDefault).Scan(&text.Alt, &text.Caption, &missingTranslation)
	if errors.Is(err, pgx.ErrNoRows) {
		return Text{}, ErrNotFound
	}
	if err != nil {
		return Text{}, err
	}
	text.AltFallback = !isDefault && missingTranslation
	text.CaptionFallback = !isDefault && missingTranslation
	return text, nil
}

// TextsForStorageKeys loads the effective text and image placeholder for many
// media objects in one query. It is the batch public entry responses use, so a
// page with many images does not turn into one query per image. Default-language
// text comes from the media row; translations exist only for non-default
// languages.
func (s *Store) TextsForStorageKeys(ctx context.Context, keys []string, lang string, defaultLang bool) (map[string]Text, error) {
	out := make(map[string]Text, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT m.storage_key,COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),
		COALESCE(m.blurhash,''),COALESCE(m.dominant_color,''),m.focal_x,m.focal_y,m.width,m.height,left(m.sha256,8)
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$2 AND NOT $3
		WHERE m.status='live' AND m.storage_key = ANY($1::text[])`, keys, lang, defaultLang)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var text Text
		var width, height *int
		if err := rows.Scan(&key, &text.Alt, &text.Caption, &text.Blurhash, &text.DominantColor, &text.FocalX, &text.FocalY, &width, &height, &text.Version); err != nil {
			return nil, err
		}
		if width != nil && height != nil {
			text.Width, text.Height = *width, *height
		}
		text.Lang = lang
		out[key] = text
	}
	return out, rows.Err()
}

func (s *Store) language(ctx context.Context, lang string) (string, bool, error) {
	lang = strings.TrimSpace(lang)
	var code string
	var isDefault bool
	var err error
	if lang == "" {
		err = s.pool.QueryRow(ctx, `SELECT code, true FROM languages WHERE is_default`).Scan(&code, &isDefault)
	} else {
		err = s.pool.QueryRow(ctx, `SELECT code, is_default FROM languages WHERE code=$1`, lang).Scan(&code, &isDefault)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ValidationError{Msg: "unknown lang", Field: "lang"}
	}
	if err != nil {
		return "", false, err
	}
	return code, isDefault, nil
}

// UpdateText replaces the alt text and caption for lang. Empty lang names the
// default language, whose values stay on the media row for compatibility.
func (s *Store) UpdateText(ctx context.Context, id uuid.UUID, lang string, text Text, user *auth.User) (Item, error) {
	text.Alt = strings.TrimSpace(text.Alt)
	text.Caption = strings.TrimSpace(text.Caption)
	lang, isDefault, err := s.language(ctx, lang)
	if err != nil {
		return Item{}, err
	}
	current, err := s.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !canManage(user, current.UploadedBy) {
		return Item{}, ErrForbidden
	}
	currentText, err := s.GetText(ctx, id, lang)
	if err != nil {
		return Item{}, err
	}
	if text.Alt != currentText.Alt {
		if err := validateAlt(text.Alt); err != nil {
			return Item{}, err
		}
	}
	if text.Caption != currentText.Caption {
		if err := validateCaption(text.Caption); err != nil {
			return Item{}, err
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if isDefault {
			if _, err := tx.Exec(ctx, `UPDATE media SET alt=$2,caption=$3 WHERE id=$1`, id, text.Alt, text.Caption); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `INSERT INTO media_translations (media_id,lang,alt,caption,updated_at) VALUES ($1,$2,$3,$4,now())
				ON CONFLICT (media_id,lang) DO UPDATE SET alt=excluded.alt,caption=excluded.caption,updated_at=now()`, id, lang, text.Alt, text.Caption); err != nil {
				return err
			}
		}
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()},
			mediaChange(ctx, user, "Edited text of file '"+current.Filename+"'"))
	})
	if err != nil {
		return Item{}, err
	}
	current.Alt = text.Alt
	current.Caption = text.Caption
	return current, nil
}

// deleteLockTimeout bounds how long Delete waits for a lock, because it keeps the
// entries that use the file from being saved until it has them all.
const deleteLockTimeout = time.Second

// errFileBusy reports a delete that gave up waiting for a lock.
var errFileBusy = db.Conflict("the file or an entry that uses it is being changed; try again")

// errFileChanged reports a replace of a file that another replace or an import
// changed while the new one was received, checked and uploaded.
var errFileChanged = db.Conflict("the file changed while it was being replaced; reload it and try again")

// errScheduledCover reports a file that scheduled work uses, as its cover or
// elsewhere, and that a user without the right to publish that work wants to
// change.
var errScheduledCover = db.Conflict("the file is used in scheduled work you may not publish")

// errNewCover reports an entry that got the file as its cover while Delete or
// Replace waited for its locks.
var errNewCover = db.Conflict("the file just became the cover of another entry; try again")

// coveredEntries selects the entries that use file $1 as their cover: those a
// delete clears it from and those a release holds with it.
const coveredEntries = `SELECT id FROM entries WHERE cover_media_id = $1
	OR id IN (SELECT entry_id FROM entry_drafts WHERE cover_media_id = $1)
	OR id IN (SELECT entry_id FROM release_entries WHERE cover_media_id = $1 AND release_status <> 'published') ORDER BY id`

// Delete removes a file and clears it as a cover. It is ErrForbidden unless
// user may manage the file, and a conflict, with nothing changed, when the file
// stays in use by other writes or is used in scheduled work that user may not
// publish.
func (s *Store) Delete(ctx context.Context, id uuid.UUID, user *auth.User) (Item, error) {
	var item Item
	var err error
	for range 5 {
		if item, err = s.delete(ctx, id, user); !errors.Is(err, errNewCover) {
			break
		}
	}
	if db.IsLockTimeout(err) {
		return Item{}, errFileBusy
	}
	return item, err
}

func (s *Store) delete(ctx context.Context, id uuid.UUID, user *auth.User) (Item, error) {
	deleted := Item{ID: id}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, deleteLockTimeout.String()); err != nil {
			return err
		}
		// Refused here, a user without the right holds no lock that a save waits
		// for. The deleted row is checked again below.
		if err := checkManageTx(ctx, tx, id, user); err != nil {
			return err
		}
		// The delete clears the cover of these entries, so they come first, in
		// the order db.InTx gives.
		locked, err := entryIDs(ctx, tx, coveredEntries+` FOR NO KEY UPDATE`, id)
		if err != nil {
			return err
		}
		// With the file locked no entry can take it as its cover. Locking one that
		// did so meanwhile would break the order, so Delete starts again.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		covered, err := entryIDs(ctx, tx, coveredEntries, id)
		if err != nil {
			return err
		}
		inOrder := make(map[uuid.UUID]bool, len(locked))
		for _, entry := range locked {
			inOrder[entry] = true
		}
		for _, entry := range covered {
			if !inOrder[entry] {
				return errNewCover
			}
		}
		if err := checkScheduledUseTx(ctx, tx, id, user); err != nil {
			return err
		}
		// The delete takes the theme's row with it, so this comes first.
		themeTags, err := themeTagsTx(ctx, tx, id)
		if err != nil {
			return err
		}
		// The key comes from the deleted row itself: a signed-upload completion can
		// move it to its final key until the row lock is ours.
		var key, version, name string
		var owner *uuid.UUID
		err = tx.QueryRow(ctx, `DELETE FROM media WHERE id=$1 RETURNING storage_key,left(sha256,8),uploaded_by,filename`, id).Scan(&key, &version, &owner, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !canManage(user, owner) {
			return ErrForbidden
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, append(fileTags(id, key, version), themeTags...),
			mediaChange(ctx, user, "Deleted file '"+name+"'")); err != nil {
			return err
		}
		// The object delete and the second purge run as a job queued with the
		// row deletion, so neither is lost if this process stops after commit.
		deleted.Filename = name
		_, err = s.jobs.InsertTx(ctx, tx, PurgeDeletedArgs{ID: id, Key: key, Version: version}, nil)
		return err
	})
	return deleted, err
}

// themeTagsTx returns the tag of every page when a theme shows the file, such
// as a logo: each page has it, and none carries the file's own tag for it.
func themeTagsTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]string, error) {
	var used bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM theme_options WHERE media_id = $1)`, id).Scan(&used)
	if err != nil || !used {
		return nil, err
	}
	return []string{"site"}, nil
}

// checkManageTx is ErrForbidden unless user may manage the file. It takes no lock.
func checkManageTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, user *auth.User) error {
	var ownerID *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT uploaded_by FROM media WHERE id = $1`, id).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !canManage(user, ownerID) {
		return ErrForbidden
	}
	return nil
}

// checkScheduledUseTx refuses a change to a file that work due to go live
// uses, as its cover, in its body, as its share image or in a media field,
// unless user may publish that work: the change would alter or stop what someone
// else scheduled. media_references has no rows for releases, so their few
// scheduled entries are read here.
func checkScheduledUseTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, user *auth.User) error {
	rows, err := tx.Query(ctx, `SELECT e.author_id FROM media_references r JOIN entries e ON e.id = r.entry_id
			LEFT JOIN entry_drafts d ON d.entry_id = e.id
			WHERE r.media_id = $1 AND CASE WHEN r.in_draft THEN d.publish_at IS NOT NULL ELSE e.status = 'scheduled' END
		UNION SELECT e.author_id FROM release_entries p JOIN entries e ON e.id = p.entry_id JOIN media m ON m.id = $1
			LEFT JOIN media_field_keys k ON k.type = p.type
			WHERE p.release_status = 'scheduled' AND (p.cover_media_id = m.id
				OR m.storage_key = ANY (media_reference_keys(p.body::text))
				OR m.storage_key = ANY (media_reference_keys(COALESCE(p.seo->>'og_image', '')))
				OR EXISTS (SELECT 1 FROM jsonb_each_text(p.fields) f WHERE f.value = m.id::text AND (k.keys IS NULL OR f.key = ANY (k.keys))))`, id)
	if err != nil {
		return err
	}
	authors, err := pgx.CollectRows(rows, pgx.RowTo[*uuid.UUID])
	if err != nil {
		return err
	}
	for _, author := range authors {
		if !auth.CanPublishEntry(user, author) {
			return errScheduledCover
		}
	}
	return nil
}

func entryIDs(ctx context.Context, tx pgx.Tx, sql string, media uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, sql, media)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func canManage(user *auth.User, owner *uuid.UUID) bool {
	return user != nil && (user.Has(auth.CapMediaManageAny) || owner != nil && *owner == user.ID)
}

type scanner interface{ Scan(...any) error }

func scan(row scanner, m *Item) error {
	err := row.Scan(&m.ID, &m.StorageKey, &m.Filename, &m.MIME, &m.Size, &m.Width, &m.Height, &m.Alt, &m.Caption, &m.SHA256, &m.UploadedBy, &m.CreatedAt, &m.FolderID, &m.FocalX, &m.FocalY)
	m.URL = "/media/" + m.StorageKey
	return err
}

// mediaChange names a media write for the deploy history. user, when the
// caller has one, is the actor; otherwise the request's user is.
func mediaChange(ctx context.Context, user *auth.User, summary string) deploy.Change {
	if user == nil {
		return deploy.ChangeFor(ctx, summary)
	}
	return mediaChangeBy(ctx, &user.ID, summary)
}

// mediaChangeBy is mediaChange for a caller that holds only the user's id.
func mediaChangeBy(ctx context.Context, actor *uuid.UUID, summary string) deploy.Change {
	c := deploy.ChangeFor(ctx, summary)
	if actor != nil {
		c.ActorID = actor
	}
	return c
}
