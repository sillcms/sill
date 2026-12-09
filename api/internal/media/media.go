// Package media manages uploaded media metadata and storage objects.
package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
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
	URL        string     `json:"url"`
	Sizes      []Size     `json:"sizes"`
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
}

type Store struct {
	pool     *pgxpool.Pool
	driver   storage.Driver
	notify   deploy.PublicChangeNotifier
	sizeJobs JobInserter
}

func NewStore(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, driver: driver, notify: deploy.RequireNotifier(notify)}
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

func storageKey(id uuid.UUID, at time.Time, ext string) string {
	return fmt.Sprintf("%04d/%02d/%s%s", at.Year(), at.Month(), id, ext)
}

func (s *Store) Create(ctx context.Context, filename, alt, caption string, r io.Reader, max int64, user *auth.User) (Item, error) {
	alt = strings.TrimSpace(alt)
	caption = strings.TrimSpace(caption)
	if err := validateText(alt, caption); err != nil {
		return Item{}, err
	}
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return Item{}, err
	}
	if int64(len(data)) > max {
		return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
	}
	mime := storage.Sniff(data)
	ext, ok := allowed[mime]
	if !ok {
		return Item{}, ValidationError{Msg: "unsupported file type", Field: "file"}
	}
	data, widthValue, heightValue, err := sanitizeUpload(data, mime)
	if err != nil {
		return Item{}, err
	}
	id := uuid.New()
	now := time.Now().UTC()
	key := storageKey(id, now, ext)
	var width, height *int
	if widthValue > 0 {
		width, height = &widthValue, &heightValue
	}
	sum := sha256.Sum256(data)
	if err := s.driver.Put(ctx, key, bytes.NewReader(data), int64(len(data)), mime); err != nil {
		return Item{}, err
	}
	item := Item{ID: id, StorageKey: key, Filename: filepath.Base(filename), MIME: mime, Size: int64(len(data)), Width: width, Height: height, Alt: alt, Caption: caption, SHA256: hex.EncodeToString(sum[:]), UploadedBy: &user.ID, CreatedAt: now, Sizes: []Size{}}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO media (id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING created_at`, item.ID, key, item.Filename, mime, item.Size, width, height, item.Alt, item.Caption, item.SHA256, user.ID, now).Scan(&item.CreatedAt)
		if err != nil {
			return err
		}
		if err := s.enqueueSizes(ctx, tx, id, key, mime); err != nil {
			return err
		}
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()})
	})
	if err != nil {
		_ = s.driver.Delete(ctx, key)
		return Item{}, err
	}
	item.URL = "/media/" + key
	return item, nil
}

func (s *Store) List(ctx context.Context, limit, offset int) ([]Item, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at FROM media WHERE status='live' ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return items, s.attachSizes(ctx, items)
}

// ListLocalized returns live media with alt text and captions resolved for
// lang, falling back to the default-language values kept on media.
func (s *Store) ListLocalized(ctx context.Context, limit, offset int, lang string) ([]Item, error) {
	lang, isDefault, err := s.language(ctx, lang)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT m.id,m.storage_key,m.filename,m.mime,m.size,m.width,m.height,
		COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),m.sha256,m.uploaded_by,m.created_at
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$3 AND NOT $4
		WHERE m.status='live' ORDER BY m.created_at DESC,m.id DESC LIMIT $1 OFFSET $2`, limit, offset, lang, isDefault)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return items, s.attachSizes(ctx, items)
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
	err := scan(s.pool.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at FROM media WHERE id=$1`, id), &m)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, err
	}
	items := []Item{m}
	if err := s.attachSizes(ctx, items); err != nil {
		return Item{}, err
	}
	return items[0], nil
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

// TextsForStorageKeys loads the effective text for many media objects in one
// query. It is the batch public entry responses use, so a page with many images
// does not turn into one query per image. Default-language text comes from the
// media row; translations exist only for non-default languages.
func (s *Store) TextsForStorageKeys(ctx context.Context, keys []string, lang string, defaultLang bool) (map[string]Text, error) {
	out := make(map[string]Text, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT m.storage_key,COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption)
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$2 AND NOT $3
		WHERE m.status='live' AND m.storage_key = ANY($1::text[])`, keys, lang, defaultLang)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var text Text
		if err := rows.Scan(&key, &text.Alt, &text.Caption); err != nil {
			return nil, err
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
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()})
	})
	if err != nil {
		return Item{}, err
	}
	current.Alt = text.Alt
	current.Caption = text.Caption
	return current, nil
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID, user *auth.User) error {
	keys, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]string, error) {
		// Locking first means the sizes read next include any a running sizes
		// job committed while this waited.
		if _, err := tx.Exec(ctx, `SELECT FROM media WHERE id=$1 FOR UPDATE`, id); err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `SELECT storage_key FROM media_sizes WHERE media_id=$1`, id)
		if err != nil {
			return nil, err
		}
		sizeKeys, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		// The key comes from the deleted row itself: a signed-upload completion can
		// move it to its final key until the row lock is ours.
		var key, mime string
		var owner *uuid.UUID
		err = tx.QueryRow(ctx, `DELETE FROM media WHERE id=$1 RETURNING storage_key,mime,uploaded_by`, id).Scan(&key, &mime, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if !canManage(user, owner) {
			return nil, ErrForbidden
		}
		keys := append([]string{key}, sizeKeys...)
		if resizable(mime) {
			// A sizes job that failed part way leaves copies no row records.
			for _, k := range possibleSizeKeys(key) {
				if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
		return keys, s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()})
	})
	if err != nil {
		return err
	}
	return deleteObjects(ctx, s.driver, keys)
}

func canManage(user *auth.User, owner *uuid.UUID) bool {
	return user != nil && (user.Has(auth.CapMediaManageAny) || owner != nil && *owner == user.ID)
}

type scanner interface{ Scan(...any) error }

func scan(row scanner, m *Item) error {
	err := row.Scan(&m.ID, &m.StorageKey, &m.Filename, &m.MIME, &m.Size, &m.Width, &m.Height, &m.Alt, &m.Caption, &m.SHA256, &m.UploadedBy, &m.CreatedAt)
	m.URL = "/media/" + m.StorageKey
	return err
}
