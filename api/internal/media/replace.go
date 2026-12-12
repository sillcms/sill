package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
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
		return item, s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + oldKey})
	})
	if err != nil {
		if newKey != "" {
			_ = s.driver.Delete(ctx, newKey)
		}
		return Item{}, err
	}
	if err := s.driver.Delete(ctx, oldKey); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return Item{}, fmt.Errorf("delete replaced media object: %w", err)
	}
	// As in Delete: a request between the first purge and the object's removal
	// can cache a resized copy of the old file, so purge again once it is gone.
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + oldKey})
	})
	if err != nil {
		return Item{}, err
	}
	return item, nil
}
