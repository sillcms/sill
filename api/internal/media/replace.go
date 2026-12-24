package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// Replace overwrites a live file's bytes under its own storage key, keeping
// its id, filename, texts and folder. The new file must have the same type.
//
// The row stays locked from the last check through the storage write to the
// update, so a second replace or a delete of the same file waits for this one:
// the stored bytes and the row's sha256 always come from the same request. The
// entries that use the file are locked meanwhile, so what can take long comes
// before: checking the new file and, where the storage can copy, uploading it.
//
// was is what StoredFile returned before the caller read any of the new file.
// A file that changed since then is not overwritten: the replace is a conflict.
func (s *Store) Replace(ctx context.Context, id uuid.UUID, was StoredFile, r io.Reader, max int64, user *auth.User) (Item, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return Item{}, err
	}
	if int64(len(data)) > max {
		return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
	}
	requestCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, storageWorkLimit)
	defer cancel()
	// Checked here, a refused request neither uploads nor holds a lock that a
	// save waits for. The locked row is checked again below.
	var now StoredFile
	var mime string
	var owner *uuid.UUID
	err = s.pool.QueryRow(ctx, `SELECT storage_key,sha256,mime,uploaded_by FROM media WHERE id=$1 AND status='live'`, id).Scan(&now.key, &now.sha256, &mime, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, err
	}
	if !canManage(user, owner) {
		return Item{}, ErrForbidden
	}
	if now != was {
		return Item{}, errFileChanged
	}
	if storage.Sniff(data) != mime {
		return Item{}, ValidationError{Msg: fmt.Sprintf("Replacement must be the same file type as the original (%s)", mime), Field: "file"}
	}
	upload, err := PrepareUpload(bytes.NewReader(data), max)
	if err != nil {
		return Item{}, err
	}
	put := func(key string) error {
		return s.driver.Put(ctx, key, bytes.NewReader(upload.Data), upload.Size, upload.MIME)
	}
	store := put
	if copier, ok := s.driver.(storage.Copier); ok {
		uploaded := pendingKeyPrefix + attemptKey(id, uuid.New(), time.Now().UTC(), allowed[mime])
		defer func() {
			cleanupCtx, cancelCleanup := context.WithTimeout(requestCtx, storageCleanupLimit)
			defer cancelCleanup()
			_ = s.driver.Delete(cleanupCtx, uploaded) // the cleanup job deletes one that stays
		}()
		if err := put(uploaded); err != nil {
			return Item{}, err
		}
		store = func(key string) error { return copier.Copy(ctx, uploaded, key) }
	}
	var item Item
	for range 5 {
		item, err = s.replace(ctx, id, was, upload.UploadMetadata, store, user)
		if !errors.Is(err, errNewCover) {
			break
		}
	}
	if err != nil {
		return Item{}, err
	}
	return item, nil
}

// StoredFile is the bytes that a media row stands for.
type StoredFile struct{ key, sha256 string }

// StoredFile returns the file that a replacement of id starts from, the zero
// value when there is none: Replace reports that.
func (s *Store) StoredFile(ctx context.Context, id uuid.UUID) (StoredFile, error) {
	var f StoredFile
	err := s.pool.QueryRow(ctx, `SELECT storage_key,sha256 FROM media WHERE id=$1 AND status='live'`, id).Scan(&f.key, &f.sha256)
	if errors.Is(err, pgx.ErrNoRows) {
		return StoredFile{}, nil
	}
	return f, err
}

// replace has store write the new bytes under the file's key, if the row still
// stands for was: an import can have brought another file back under the id.
func (s *Store) replace(ctx context.Context, id uuid.UUID, was StoredFile, upload UploadMetadata, store func(key string) error, user *auth.User) (Item, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return Item{}, err
		}
		// The entries that already use the file cannot be scheduled while the
		// check below runs. They come before the file, in the order db.InTx gives.
		locked, err := entryIDs(ctx, tx, coveredEntries+` FOR NO KEY UPDATE`, id)
		if err != nil {
			return Item{}, err
		}
		var now StoredFile
		var oldVersion string
		var owner *uuid.UUID
		err = tx.QueryRow(ctx, `SELECT storage_key,sha256,left(sha256,8),uploaded_by FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id).Scan(&now.key, &now.sha256, &oldVersion, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if !canManage(user, owner) {
			return Item{}, ErrForbidden
		}
		if now != was {
			return Item{}, errFileChanged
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
		if err := store(was.key); err != nil {
			return Item{}, err
		}
		var m Item
		err = scan(tx.QueryRow(ctx, `UPDATE media SET size=$2,width=$3,height=$4,sha256=$5,blurhash=NULLIF($6,''),dominant_color=NULLIF($7,''),focal_x=NULL,focal_y=NULL
			WHERE id=$1 RETURNING id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y`,
			id, upload.Size, upload.Width, upload.Height, upload.SHA256, upload.Blurhash, upload.DominantColor), &m)
		if err != nil {
			return Item{}, err
		}
		return m, s.notify.PublicContentChangedTx(ctx, tx, fileTags(id, was.key, oldVersion),
			mediaChange(ctx, user, "Replaced file '"+m.Filename+"'"))
	})
}
