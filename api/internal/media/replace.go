package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strconv"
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

// FileID returns the media id in a storage key's file name: <id>.<ext> for an
// upload, or <id>-<n>.<ext> after its file was replaced n times.
func FileID(name string) (uuid.UUID, bool) {
	stem := strings.TrimSuffix(name, path.Ext(name))
	if id, err := uuid.Parse(stem); err == nil {
		return id, true
	}
	i := strings.LastIndexByte(stem, '-')
	if i < 0 || fileVersion(stem[i+1:]) == 0 {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(stem[:i])
	return id, err == nil
}

// fileVersion parses the n of <id>-<n>, written without leading zeros, or
// returns 0.
func fileVersion(s string) int {
	if s == "" || s[0] == '0' || len(s) > 9 {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || strconv.Itoa(n) != s {
		return 0
	}
	return n
}

// replacementKey is the key for the next file of the media item stored at
// current. The version only grows, so a replace never writes over bytes a
// cache may still hold under an earlier key.
func replacementKey(current string, id uuid.UUID, at time.Time, ext string) string {
	name := path.Base(current)
	stem := strings.TrimSuffix(name, path.Ext(name))
	n := 0
	if v, ok := strings.CutPrefix(stem, id.String()+"-"); ok {
		n = fileVersion(v)
	}
	return fmt.Sprintf("%04d/%02d/%s-%d%s", at.Year(), at.Month(), id, n+1, ext)
}

// removeReplaced deletes a replaced file's earlier object, purges its tags
// again and drops its media_replaced_objects row. As in Delete, the second
// purge drops a resized copy of the old file a request could cache between
// the replace's purge and the object's removal.
// A key some media row still stores is never deleted, so a stray row cannot
// remove a current file.
func removeReplaced(ctx context.Context, pool *pgxpool.Pool, driver storage.Driver, notify deploy.PublicChangeNotifier, id uuid.UUID, key string) error {
	var unused bool
	if err := pool.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM media WHERE storage_key=$1)`, key).Scan(&unused); err != nil {
		return err
	}
	if unused {
		if err := driver.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return fmt.Errorf("delete replaced media object: %w", err)
		}
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + key}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM media_replaced_objects WHERE storage_key=$1`, key)
		return err
	})
}

func isImage(mime string) bool { return strings.HasPrefix(mime, "image/") }

// Replace stores a new file for a live media item and keeps its id, folder,
// alt text and captions, so every entry that uses it shows the new file. The
// focal point is kept only when the dimensions stay the same.
func (s *Store) Replace(ctx context.Context, id uuid.UUID, filename string, r io.Reader, max int64, user *auth.User) (Item, error) {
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
	var width, height *int
	if widthValue > 0 {
		width, height = &widthValue, &heightValue
	}
	sum := sha256.Sum256(data)
	hash, dominant := placeholder(data, mime)

	var oldKey, newKey string
	item, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		var item Item
		// The row lock makes concurrent replaces take turns, so two never pick
		// the same new key.
		err := scan(tx.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id), &item)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if !canManage(user, item.UploadedBy) {
			return Item{}, ErrForbidden
		}
		if isImage(item.MIME) != isImage(mime) {
			return Item{}, ValidationError{Msg: "the new file must be the same kind as the old one: an image for an image, a document for a document", Field: "file"}
		}
		key := replacementKey(item.StorageKey, id, time.Now().UTC(), ext)
		if err := s.driver.Put(ctx, key, bytes.NewReader(data), int64(len(data)), mime); err != nil {
			return Item{}, err
		}
		oldKey, newKey = item.StorageKey, key
		if _, err := tx.Exec(ctx, `INSERT INTO media_past_keys (storage_key,media_id,width,height) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, oldKey, id, item.Width, item.Height); err != nil {
			return Item{}, err
		}
		item.StorageKey, item.Filename, item.MIME, item.Size = key, cleanFilename(filename, ext), mime, int64(len(data))
		item.Width, item.Height, item.SHA256 = width, height, hex.EncodeToString(sum[:])
		err = tx.QueryRow(ctx, `UPDATE media SET storage_key=$2,filename=$3,mime=$4,size=$5,width=$6,height=$7,sha256=$8,
			blurhash=NULLIF($9,''),dominant_color=NULLIF($10,''),
			focal_x=CASE WHEN width IS NOT DISTINCT FROM $6 AND height IS NOT DISTINCT FROM $7 THEN focal_x END,
			focal_y=CASE WHEN width IS NOT DISTINCT FROM $6 AND height IS NOT DISTINCT FROM $7 THEN focal_y END
			WHERE id=$1 RETURNING focal_x,focal_y`,
			id, key, item.Filename, mime, item.Size, width, height, item.SHA256, hash, dominant).Scan(&item.FocalX, &item.FocalY)
		if err != nil {
			return Item{}, err
		}
		item.URL = "/media/" + key
		// The old object's removal is recorded with the replace, so a failed
		// delete or a crash after the commit leaves it for the cleanup job.
		if _, err := tx.Exec(ctx, `INSERT INTO media_replaced_objects (storage_key,media_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, oldKey, id); err != nil {
			return Item{}, err
		}
		return item, s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + oldKey})
	})
	if err != nil {
		if newKey != "" {
			_ = s.driver.Delete(ctx, newKey)
		}
		return Item{}, err
	}
	// The replace has committed, so a failed removal does not fail it: the
	// hourly cleanup job retries the row recorded above.
	if err := removeReplaced(ctx, s.pool, s.driver, s.notify, id, oldKey); err != nil {
		slog.WarnContext(ctx, "replaced media object left for cleanup", "media_id", id, "storage_key", oldKey, "error", err)
	}
	return item, nil
}
