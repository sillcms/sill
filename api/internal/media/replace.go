package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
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
//
// When the storage or the database fails after the new bytes may be stored, the
// old file is put back. An UnsettledReplaceError says that this failed too, and
// that the cleanup job tries it again.
func (s *Store) Replace(ctx context.Context, id uuid.UUID, was StoredFile, r io.Reader, max int64, user *auth.User) (Item, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return Item{}, err
	}
	if int64(len(data)) > max {
		return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
	}
	// A recovery that starts early can use what the work left of its time.
	settleCtx, cancelSettle := context.WithTimeout(ctx, storageWorkLimit+storageCleanupLimit)
	defer cancelSettle()
	ctx, cancel := context.WithTimeout(settleCtx, storageWorkLimit)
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
	attempt := uuid.New()
	old := PurgeDeletedArgs{ID: id, Key: was.key, Version: fileVersion(was.sha256)}
	kept := keptKey(old, attempt)
	store := put
	uploaded := ""
	if copier, ok := s.driver.(storage.Copier); ok {
		uploaded = pendingKeyPrefix + attemptKey(id, attempt, time.Now().UTC(), allowed[mime])
		err = put(uploaded)
		store = func(key string) error { return copier.Copy(ctx, uploaded, key) }
	}
	var item Item
	written := false
	if err == nil {
		for range 5 {
			item, err = s.replace(ctx, id, was, upload.UploadMetadata, kept, func(key string) error {
				written = true
				return store(key)
			}, user)
			if !errors.Is(err, errNewCover) {
				break
			}
		}
	}
	if uploaded != "" {
		defer s.discard(settleCtx, uploaded)
	}
	if err != nil && written {
		now, settleErr := s.settleReplace(settleCtx, old, kept, user)
		if settleErr != nil {
			return Item{}, &UnsettledReplaceError{Kept: kept, Err: errors.Join(err, settleErr)}
		}
		if now.SHA256 == upload.SHA256 && now.SHA256 != was.sha256 {
			return now, nil // the commit worked and only its answer was lost
		}
		return Item{}, err
	}
	s.discard(settleCtx, kept)
	if err != nil {
		return Item{}, err
	}
	return item, nil
}

// replaceKeyPrefix holds the old file of each replace that is not settled: it
// still runs, its recovery failed, or its server stopped halfway. It is under
// pendingKeyPrefix so that it is never served.
const replaceKeyPrefix = pendingKeyPrefix + "replace/"

// keptKey names the copy of the old file that a replace keeps. The name tells the
// cleanup job which file it was, also when its row is gone. It is one path segment,
// because local storage would keep the directories of a longer one; a key that
// madeKey accepts has no underscore.
func keptKey(old PurgeDeletedArgs, attempt uuid.UUID) string {
	return replaceKeyPrefix + old.ID.String() + "." + attempt.String() + "." + old.Version + "." + strings.ReplaceAll(old.Key, "/", "_")
}

// keptFor returns the file in a key that keptKey made, and false for another key.
func keptFor(kept string) (PurgeDeletedArgs, bool) {
	name, ok := strings.CutPrefix(kept, replaceKeyPrefix)
	parts := strings.SplitN(name, ".", 4)
	if !ok || len(parts) != 4 {
		return PurgeDeletedArgs{}, false
	}
	id, err := uuid.Parse(parts[0])
	return PurgeDeletedArgs{ID: id, Key: strings.ReplaceAll(parts[3], "_", "/"), Version: parts[2]}, err == nil
}

// UnsettledReplaceError reports a failed replace after which the file's address
// may serve the old bytes or the new ones. The old file is at Kept, unless it
// was missing before the replace, and the cleanup job works from there.
type UnsettledReplaceError struct {
	Kept string
	Err  error
}

func (e *UnsettledReplaceError) Error() string {
	return fmt.Sprintf("media replace: stored bytes and row may differ, old file kept at %s: %v", e.Kept, e.Err)
}

func (e *UnsettledReplaceError) Unwrap() error { return e.Err }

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

// replace copies the old bytes to kept and has store write the new ones under
// the file's key, if the row still stands for was: an import can have brought
// another file back under the id.
func (s *Store) replace(ctx context.Context, id uuid.UUID, was StoredFile, upload UploadMetadata, kept string, store func(key string) error, user *auth.User) (Item, error) {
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
		if err := checkScheduledUseTx(ctx, tx, id, user); err != nil {
			return Item{}, err
		}
		// Copied under the lock: before it, the key can hold the bytes of another
		// replace that is about to fail. A file that is missing has nothing to keep.
		if err := s.copyObject(ctx, was.key, kept, upload.MIME); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return Item{}, err
		}
		if err := store(was.key); err != nil {
			// The storage can have written the file although its answer was lost.
			if s.checkSum(ctx, was.key, upload.SHA256) != nil {
				return Item{}, err
			}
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

// settleReplace brings the file old and its row in step after a replace that
// failed or stopped halfway, and then deletes the old file it kept. That file is
// the record that something is left to do, so it goes only when the bytes match the
// row and the purge of what visitors fetched meanwhile is committed. Until then
// the cleanup job calls this again. The purge is due also when the bytes match
// already: another call can have put the file back and failed to commit.
//
// The item is the row's, or the zero value when no row names the file any more.
func (s *Store) settleReplace(ctx context.Context, old PurgeDeletedArgs, kept string, user *auth.User) (Item, error) {
	item, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return Item{}, err
		}
		var item Item
		// The lock waits for the replace's transaction, which can still be
		// committing. It lets an entry that uses the file be saved meanwhile.
		err := scan(tx.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y
			FROM media WHERE id=$1 AND status='live' FOR NO KEY UPDATE`, old.ID), &item)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Item{}, err
		}
		if item.StorageKey != old.Key {
			// The file was deleted, and an import can have brought it back under
			// another key. A write that ends late can store the file again after the
			// delete's job removed it, so that job runs once more.
			_, err := s.jobs.InsertTx(ctx, tx, old, nil)
			return Item{}, err
		}
		change := deploy.Change{Kind: deploy.KindRepurge}
		if fileErr := s.checkSum(ctx, item.StorageKey, item.SHA256); fileErr != nil {
			// What a replace keeps can be the bytes of an earlier one that is not
			// settled either. The row's file is then what the earlier one kept.
			if err := s.checkSum(ctx, kept, item.SHA256); err != nil {
				return Item{}, errors.Join(fileErr, err)
			}
			if err := s.copyObject(ctx, kept, item.StorageKey, item.MIME); err != nil {
				if sumErr := s.checkSum(ctx, item.StorageKey, item.SHA256); sumErr != nil {
					return Item{}, errors.Join(err, sumErr)
				}
			}
			change = mediaChange(ctx, user, "Put back file '"+item.Filename+"' after a failed replace")
		}
		return item, s.notify.PublicContentChangedTx(ctx, tx, fileTags(item.ID, item.StorageKey, fileVersion(item.SHA256)), change)
	})
	if err != nil {
		return Item{}, err
	}
	s.discard(ctx, kept)
	return item, nil
}

// discard deletes a temporary file under pendingKeyPrefix. It does not wait long
// for the storage, because the cleanup job deletes one that stays.
func (s *Store) discard(ctx context.Context, key string) {
	ctx, cancel := context.WithTimeout(ctx, storageCleanupLimit)
	defer cancel()
	_ = s.driver.Delete(ctx, key)
}

// copyObject copies a stored file to another key, inside the storage where the
// storage can.
func (s *Store) copyObject(ctx context.Context, from, to, mime string) error {
	if copier, ok := s.driver.(storage.Copier); ok {
		return copier.Copy(ctx, from, to)
	}
	r, err := s.driver.Open(ctx, from)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return s.driver.Put(ctx, to, r, -1, mime)
}

// checkSum returns an error unless the bytes at key have the sha256 want.
func (s *Store) checkSum(ctx context.Context, key, want string) error {
	sum, err := s.storedSum(ctx, key)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	if sum != want {
		return fmt.Errorf("%s has sha256 %s, want %s", key, sum, want)
	}
	return nil
}

// storedSum returns the sha256 of the bytes at key. An ETag would not do: a
// bucket that encrypts, or an upload in parts, gives equal bytes another one.
func (s *Store) storedSum(ctx context.Context, key string) (string, error) {
	r, err := s.driver.Open(ctx, key)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
