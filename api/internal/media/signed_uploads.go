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
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

var ErrSignedUploadsUnsupported = errors.New("signed uploads require s3 media storage")

// SignedUpload is the browser upload grant returned for a pending media row.
type SignedUpload struct {
	ID        uuid.UUID         `json:"id"`
	UploadURL string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
	Filename  string            `json:"-"`
}

// Browser uploads land under this prefix and are never served; completion copies
// the checked bytes to their final key.
const pendingKeyPrefix = "pending/"

const signedUploadTTL = 15 * time.Minute

// storageWorkLimit bounds a transaction that reads or writes storage while it
// holds a media row. Completing a 10 MiB upload reads and writes the file once
// each, which takes just under 3 minutes at 1 Mbit/s. The limit is shorter
// than the 5 minutes a restore waits for open transactions. Tests shorten it.
var storageWorkLimit = 4 * time.Minute

// storageCleanupLimit bounds what follows such a transaction, except that a failed
// replace also has the time its transaction left. Together with storageWorkLimit
// it stays below the same 5 minutes. Tests shorten it.
var storageCleanupLimit = 30 * time.Second

// replaceLimit is the longest that a replace can run, its recovery included.
func replaceLimit() time.Duration { return storageWorkLimit + storageCleanupLimit }

// CreateSignedUpload creates a pending row and signs one direct browser upload.
func (s *Store) CreateSignedUpload(ctx context.Context, filename, contentType string, folderID *uuid.UUID, size, max int64, user *auth.User) (SignedUpload, error) {
	signer, ok := s.driver.(storage.UploadSigner)
	if !ok {
		return SignedUpload{}, ErrSignedUploadsUnsupported
	}
	ext, ok := allowed[contentType]
	if !ok {
		return SignedUpload{}, ValidationError{Msg: "unsupported file type", Field: "content_type"}
	}
	if size <= 0 {
		return SignedUpload{}, ValidationError{Msg: "size must be greater than zero", Field: "size"}
	}
	if size > max {
		return SignedUpload{}, ValidationError{Msg: "file is too large", Field: "size"}
	}
	// A signed-upload id names the pending object, so it stays random (v4)
	// rather than time-ordered: it must not be guessed.
	id := uuid.New()
	now := time.Now().UTC()
	key := pendingKeyPrefix + storageKey(id, now, ext)
	grant, err := signer.PresignPut(ctx, key, contentType, size, signedUploadTTL)
	if err != nil {
		return SignedUpload{}, err
	}
	cleaned := cleanFilename(filename, ext)
	_, err = s.pool.Exec(ctx, `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,created_at,status,folder_id) VALUES ($1,$2,$3,$4,$5,'','',$6,$7,'pending',$8)`,
		id, key, cleaned, contentType, size, user.ID, now, folderID)
	if err != nil {
		return SignedUpload{}, mapFolderErr(err)
	}
	return SignedUpload{ID: id, UploadURL: grant.URL, Method: grant.Method, Headers: grant.Headers, ExpiresAt: grant.ExpiresAt, Filename: cleaned}, nil
}

// attemptKey names a stored upload YYYY/MM/<attempt>/<id>.<ext>. The file
// name stays the media id, because the front door and the site take an
// image's media:<id> cache tag from it; the attempt segment gives every write
// its own key, so a row recreated under a deleted row's id never shares the
// key that row's cleanup job deletes.
func attemptKey(id, attempt uuid.UUID, at time.Time, ext string) string {
	return fmt.Sprintf("%04d/%02d/%s/%s%s", at.Year(), at.Month(), attempt, id, ext)
}

// madeKey reports whether key has a form storageKey or attemptKey gives the
// file of id. Other code relies on it: cache tags come from the file name, and
// the cleanup job owns everything under pendingKeyPrefix.
func madeKey(key string, id uuid.UUID, mime string) bool {
	dir, ok := strings.CutSuffix(key, id.String()+allowed[mime])
	return ok && madeKeyDir.MatchString(dir)
}

var madeKeyDir = regexp.MustCompile(`^[0-9]{4}/(0[1-9]|1[0-2])/([0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}/)?$`)

// CompleteSignedUpload validates the uploaded object and makes its pending row live.
func (s *Store) CompleteSignedUpload(ctx context.Context, id uuid.UUID, max int64, user *auth.User) (Item, error) {
	statter, ok := s.driver.(storage.StatDriver)
	if !ok {
		return Item{}, ErrSignedUploadsUnsupported
	}
	// finalKey is set before the checked bytes are written there, because a
	// write that ran out of time may still have stored them; any failure from
	// then on removes them again, unless the row turns out to name them.
	var pendingKey, finalKey string
	var completed Item
	// What follows the transaction must still run once the limit is over.
	requestCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, storageWorkLimit)
	defer cancel()
	item, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Item, error) {
		if err := db.AllowSlowWorkTx(ctx, tx); err != nil {
			return Item{}, err
		}
		var item Item
		var status string
		err := tx.QueryRow(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,status FROM media WHERE id=$1 FOR UPDATE`, id).
			Scan(&item.ID, &item.StorageKey, &item.Filename, &item.MIME, &item.Size, &item.Width, &item.Height, &item.Alt, &item.Caption, &item.SHA256, &item.UploadedBy, &item.CreatedAt, &item.FolderID, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if !canManage(user, item.UploadedBy) {
			return Item{}, ErrForbidden
		}
		if status != "pending" {
			return Item{}, ValidationError{Msg: "upload is not pending"}
		}

		stat, err := statter.Stat(ctx, item.StorageKey)
		if errors.Is(err, storage.ErrNotFound) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		if stat.Size > max {
			_ = s.driver.Delete(ctx, item.StorageKey)
			return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
		}
		if stat.Size != item.Size {
			_ = s.driver.Delete(ctx, item.StorageKey)
			return Item{}, ValidationError{Msg: "uploaded file size does not match the declared size", Field: "file"}
		}
		r, err := s.driver.Open(ctx, item.StorageKey)
		if errors.Is(err, storage.ErrNotFound) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		data, readErr := io.ReadAll(io.LimitReader(r, max+1))
		closeErr := r.Close()
		if readErr != nil {
			return Item{}, readErr
		}
		if closeErr != nil {
			return Item{}, closeErr
		}
		mime := storage.Sniff(data)
		if mime != item.MIME {
			_ = s.driver.Delete(ctx, item.StorageKey)
			return Item{}, ValidationError{Msg: "unsupported file type", Field: "file"}
		}
		if int64(len(data)) > max {
			_ = s.driver.Delete(ctx, item.StorageKey)
			return Item{}, ValidationError{Msg: "file is too large", Field: "file"}
		}
		data, widthValue, heightValue, err := sanitizeUpload(data, mime)
		if err != nil {
			_ = s.driver.Delete(ctx, item.StorageKey)
			return Item{}, err
		}
		var width, height *int
		if widthValue > 0 {
			width, height = &widthValue, &heightValue
		}
		sum := sha256.Sum256(data)
		hash, dominant := placeholder(data, mime)
		item.Size = int64(len(data))
		item.Width, item.Height = width, height
		item.SHA256 = hex.EncodeToString(sum[:])

		// The signed URL stays valid after completion, so live content must live at a
		// key the URL cannot write: the checked bytes are written to their final key.
		// Each attempt gets a new key, because a failed attempt's bytes were readable
		// and a retry may carry different bytes, and the bytes under a key never change.
		pendingKey = item.StorageKey
		if !strings.HasPrefix(pendingKey, pendingKeyPrefix) {
			return Item{}, ValidationError{Msg: "upload is not pending"}
		}
		key := attemptKey(id, uuid.New(), time.Now().UTC(), path.Ext(pendingKey))
		finalKey = key
		if err := s.driver.Put(ctx, key, bytes.NewReader(data), item.Size, item.MIME); err != nil {
			return Item{}, err
		}
		result, err := tx.Exec(ctx, `UPDATE media SET status='live',storage_key=$6,size=$2,width=$3,height=$4,sha256=$5,blurhash=NULLIF($7,''),dominant_color=NULLIF($8,'') WHERE id=$1 AND status='pending'`,
			id, item.Size, width, height, item.SHA256, finalKey, hash, dominant)
		if err != nil {
			return Item{}, err
		}
		if result.RowsAffected() != 1 {
			return Item{}, ErrNotFound
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"media:" + id.String()},
			mediaChange(ctx, user, "Uploaded file '"+item.Filename+"'")); err != nil {
			return Item{}, err
		}
		completed = item
		return item, nil
	})
	cleanupCtx, cancelCleanup := context.WithTimeout(requestCtx, storageCleanupLimit)
	defer cancelCleanup()
	if err != nil {
		if finalKey == "" {
			return Item{}, err
		}
		// The commit can have worked although its answer never arrived. While
		// that is unknown the file stays: one that no row names does no harm,
		// a row without its file does.
		committed, lookupErr := s.hasStorageKey(cleanupCtx, id, finalKey)
		if lookupErr != nil {
			return Item{}, errors.Join(err, lookupErr)
		}
		if !committed {
			_ = s.driver.Delete(cleanupCtx, finalKey)
			return Item{}, err
		}
		item = completed
	}
	_ = s.driver.Delete(cleanupCtx, pendingKey)
	item.StorageKey = finalKey
	item.URL = "/media/" + item.StorageKey
	return item, nil
}

// hasStorageKey reports whether media row id names key. It waits for a
// transaction that still holds the row, so it sees how that one ended.
func (s *Store) hasStorageKey(ctx context.Context, id uuid.UUID, key string) (bool, error) {
	var has bool
	err := s.pool.QueryRow(ctx, `SELECT storage_key = $2 FROM media WHERE id = $1 FOR SHARE`, id, key).Scan(&has)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return has, err
}
