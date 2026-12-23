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
	ctx, cancel := context.WithTimeout(ctx, storageWorkLimit)
	defer cancel()
	var item Item
	for range 5 {
		item, err = s.replace(ctx, id, data, mime, user)
		if !errors.Is(err, errNewCover) {
			break
		}
	}
	if err != nil {
		return Item{}, err
	}
	return item, nil
}

func (s *Store) replace(ctx context.Context, id uuid.UUID, data []byte, mime string, user *auth.User) (Item, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return Item{}, err
		}
		// Refused here, a user without the right holds no lock that a save waits
		// for. The locked row is checked again below.
		if err := checkManageTx(ctx, tx, id, user); err != nil {
			return Item{}, err
		}
		// The entries that already use the file cannot be scheduled while the
		// check below runs. They come before the file, in the order db.InTx gives.
		locked, err := entryIDs(ctx, tx, coveredEntries+` FOR NO KEY UPDATE`, id)
		if err != nil {
			return Item{}, err
		}
		var key, current, oldVersion string
		var owner *uuid.UUID
		err = tx.QueryRow(ctx, `SELECT storage_key,mime,left(sha256,8),uploaded_by FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id).Scan(&key, &current, &oldVersion, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if !canManage(user, owner) {
			return Item{}, ErrForbidden
		}
		covered, err := entryIDs(ctx, tx, coveredEntries, id)
		if err != nil {
			return Item{}, err
		}
		inOrder := make(map[uuid.UUID]bool, len(locked))
		for _, entry := range locked {
			inOrder[entry] = true
		}
		for _, entry := range covered {
			if !inOrder[entry] {
				return Item{}, errNewCover
			}
		}
		if err := checkScheduledCoverTx(ctx, tx, id, user); err != nil {
			return Item{}, err
		}
		if _, ok := allowed[mime]; !ok || mime != current {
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
		return m, s.notify.PublicContentChangedTx(ctx, tx, fileTags(id, key, oldVersion),
			mediaChange(ctx, user, "Replaced file '"+m.Filename+"'"))
	})
}
