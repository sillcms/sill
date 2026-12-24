package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
//
// When the storage or the database fails after the new bytes may be stored, the
// old file is put back. An UnsettledReplaceError says that this failed too.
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
	attempt := attemptKey(id, uuid.New(), time.Now().UTC(), allowed[mime])
	kept, uploaded := replaceKeyPrefix+"old/"+attempt, replaceKeyPrefix+"new/"+attempt
	temporary := []string{kept}
	store := put
	if copier, ok := s.driver.(storage.Copier); ok {
		temporary = append(temporary, uploaded)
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
	cleanupCtx, cancelCleanup := context.WithTimeout(requestCtx, storageCleanupLimit)
	defer cancelCleanup()
	if err != nil && written {
		item, err = s.settleReplace(cleanupCtx, id, was, upload.SHA256, kept, user, err)
	}
	if _, unsettled := errors.AsType[*UnsettledReplaceError](err); !unsettled {
		for _, key := range temporary {
			_ = s.driver.Delete(cleanupCtx, key) // one that stays only takes space
		}
	}
	if err != nil {
		return Item{}, err
	}
	return item, nil
}

// replaceKeyPrefix holds the old and the new file of a replace that is under
// way. It is under pendingKeyPrefix so that neither is served, and the cleanup
// job leaves it alone: after an UnsettledReplaceError, or a server that stopped
// halfway, one of them can be the only copy.
const replaceKeyPrefix = pendingKeyPrefix + "replace/"

// UnsettledReplaceError reports a failed replace after which the file's address
// may serve the old bytes or the new ones. Nothing was deleted: the old file is
// at Kept, unless it was missing before the replace.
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
			if sum, sumErr := s.storedSum(ctx, was.key); sumErr != nil || sum != upload.SHA256 {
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

// settleReplace brings the file and its row back in step after a replace that
// failed with cause once it had begun to write the file's key. It returns the
// item when the replace was committed although the answer was lost, cause when
// the file is the one its row describes, and an UnsettledReplaceError when it
// could not get there.
func (s *Store) settleReplace(ctx context.Context, id uuid.UUID, was StoredFile, newSum, kept string, user *auth.User, cause error) (Item, error) {
	var item Item
	committed, inStep := false, false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return err
		}
		// The lock waits for the failed transaction, which can still be committing.
		err := scan(tx.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y
			FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id), &item)
		if errors.Is(err, pgx.ErrNoRows) {
			inStep = true // the delete's own job removes the file
			return nil
		}
		if err != nil {
			return err
		}
		now := StoredFile{item.StorageKey, item.SHA256}
		if now != was && now.sha256 == newSum {
			committed = true
			return nil
		}
		sum, err := s.storedSum(ctx, now.key)
		if err == nil && sum == now.sha256 {
			inStep = true
			return nil
		}
		if now != was {
			return errors.Join(errors.New("the file changed again and its bytes do not match"), err)
		}
		if err := s.copyObject(ctx, kept, was.key, item.MIME); err != nil {
			if sum, sumErr := s.storedSum(ctx, was.key); sumErr != nil || sum != was.sha256 {
				return errors.Join(err, sumErr)
			}
		}
		inStep = true
		// A visitor can have fetched the new bytes meanwhile.
		return s.notify.PublicContentChangedTx(ctx, tx, fileTags(id, was.key, was.sha256[:min(8, len(was.sha256))]),
			mediaChange(ctx, user, "Put back file '"+item.Filename+"' after a failed replace"))
	})
	switch {
	case committed:
		return item, nil
	case inStep:
		return Item{}, errors.Join(cause, err)
	default:
		return Item{}, &UnsettledReplaceError{Kept: kept, Err: errors.Join(cause, err)}
	}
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
