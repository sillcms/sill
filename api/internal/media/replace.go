package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// Replace overwrites a live file's bytes under its own storage key, keeping
// its id, filename, texts and folder. The new file must have the same type.
//
// The row stays locked from the read through the storage write to the update,
// so a second replace or a delete of the same file waits for this one: the
// stored bytes and the row's sha256 always come from the same request.
func (s *Store) Replace(ctx context.Context, id uuid.UUID, r io.Reader, max int64, user *auth.User) (Item, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return Item{}, err
	}
	if int64(len(data)) > max {
		return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
	}
	mime := storage.Sniff(data)
	item, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		var key, current string
		var owner *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT storage_key,mime,uploaded_by FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id).Scan(&key, &current, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if !canManage(user, owner) {
			return Item{}, ErrForbidden
		}
		if mime != current {
			return Item{}, ValidationError{Msg: fmt.Sprintf("Replacement must be the same file type as the original (%s)", current), Field: "file"}
		}
		clean, widthValue, heightValue, err := sanitizeUpload(data, mime)
		if err != nil {
			return Item{}, err
		}
		var width, height *int
		if widthValue > 0 {
			width, height = &widthValue, &heightValue
		}
		sum := sha256.Sum256(clean)
		hash, dominant := placeholder(clean, mime)
		if err := s.driver.Put(ctx, key, bytes.NewReader(clean), int64(len(clean)), mime); err != nil {
			return Item{}, err
		}
		var m Item
		err = scan(tx.QueryRow(ctx, `UPDATE media SET size=$2,width=$3,height=$4,sha256=$5,blurhash=NULLIF($6,''),dominant_color=NULLIF($7,''),focal_x=NULL,focal_y=NULL
			WHERE id=$1 RETURNING id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y`,
			id, int64(len(clean)), width, height, hex.EncodeToString(sum[:]), hash, dominant), &m)
		if err != nil {
			return Item{}, err
		}
		return m, s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + key})
	})
	if err != nil {
		return Item{}, err
	}
	// A resized copy whose render read the old bytes can be stored after the
	// purge above; purging again once the new bytes are committed drops it.
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String(), FileTagPrefix + item.StorageKey})
	})
	if err != nil {
		return Item{}, err
	}
	return item, nil
}
