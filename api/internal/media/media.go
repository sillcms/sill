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
	"strings"
	"time"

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
	SHA256     string     `json:"sha256"`
	UploadedBy *uuid.UUID `json:"uploaded_by"`
	CreatedAt  time.Time  `json:"created_at"`
	URL        string     `json:"url"`
}

type Store struct {
	pool   *pgxpool.Pool
	driver storage.Driver
	notify deploy.PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, driver: driver, notify: deploy.RequireNotifier(notify)}
}

var allowed = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif",
	"image/webp": ".webp", "image/avif": ".avif", "application/pdf": ".pdf",
}

func storageKey(id uuid.UUID, at time.Time, ext string) string {
	return fmt.Sprintf("%04d/%02d/%s%s", at.Year(), at.Month(), id, ext)
}

func (s *Store) Create(ctx context.Context, filename, alt string, r io.Reader, max int64, user *auth.User) (Item, error) {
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
	item := Item{ID: id, StorageKey: key, Filename: filepath.Base(filename), MIME: mime, Size: int64(len(data)), Width: width, Height: height, Alt: strings.TrimSpace(alt), SHA256: hex.EncodeToString(sum[:]), UploadedBy: &user.ID, CreatedAt: now}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO media (id,storage_key,filename,mime,size,width,height,alt,sha256,uploaded_by,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING created_at`, item.ID, key, item.Filename, mime, item.Size, width, height, item.Alt, item.SHA256, user.ID, now).Scan(&item.CreatedAt)
		if err != nil {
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
	rows, err := s.pool.Query(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,sha256,uploaded_by,created_at FROM media WHERE status='live' ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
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
	err := scan(s.pool.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,sha256,uploaded_by,created_at FROM media WHERE id=$1`, id), &m)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	return m, err
}

func (s *Store) UpdateAlt(ctx context.Context, id uuid.UUID, alt string, user *auth.User) (Item, error) {
	current, err := s.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !canManage(user, current.UploadedBy) {
		return Item{}, ErrForbidden
	}
	current.Alt = strings.TrimSpace(alt)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE media SET alt=$2 WHERE id=$1`, id, current.Alt); err != nil {
			return err
		}
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()})
	})
	return current, err
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID, user *auth.User) error {
	key, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (string, error) {
		// The key comes from the deleted row itself: a signed-upload completion can
		// move it to its final key until the row lock is ours.
		var key string
		var owner *uuid.UUID
		err := tx.QueryRow(ctx, `DELETE FROM media WHERE id=$1 RETURNING storage_key,uploaded_by`, id).Scan(&key, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		if err != nil {
			return "", err
		}
		if !canManage(user, owner) {
			return "", ErrForbidden
		}
		return key, s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()})
	})
	if err != nil {
		return err
	}
	err = s.driver.Delete(ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

func canManage(user *auth.User, owner *uuid.UUID) bool {
	return user != nil && (user.Has(auth.CapMediaManageAny) || owner != nil && *owner == user.ID)
}

type scanner interface{ Scan(...any) error }

func scan(row scanner, m *Item) error {
	err := row.Scan(&m.ID, &m.StorageKey, &m.Filename, &m.MIME, &m.Size, &m.Width, &m.Height, &m.Alt, &m.SHA256, &m.UploadedBy, &m.CreatedAt)
	m.URL = "/media/" + m.StorageKey
	return err
}
