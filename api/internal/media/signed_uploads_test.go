package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type signingMemoryDriver struct{ memoryDriver }

func (d *signingMemoryDriver) Stat(_ context.Context, key string) (storage.ObjectInfo, error) {
	data, ok := d.objects[key]
	if !ok {
		return storage.ObjectInfo{}, storage.ErrNotFound
	}
	return storage.ObjectInfo{Size: int64(len(data))}, nil
}

func (d *signingMemoryDriver) PresignPut(_ context.Context, key, mime string, _ int64, expires time.Duration) (storage.SignedPut, error) {
	return storage.SignedPut{URL: "https://uploads.example.test/" + key, Method: http.MethodPut, Headers: map[string]string{"Content-Type": mime}, ExpiresAt: time.Now().Add(expires)}, nil
}

// uploadSigned creates a grant, writes data to its pending key and completes it.
func uploadSigned(t *testing.T, store *Store, driver *signingMemoryDriver, user *auth.User, data []byte) (string, Item, error) {
	t.Helper()
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(data)), 1<<20, user)
	if err != nil {
		t.Fatalf("CreateSignedUpload: %v", err)
	}
	if v := grant.ID.Version(); v != 4 {
		t.Fatalf("signed upload id version = %d, want 4 (random)", v)
	}
	var pendingKey string
	if err := store.pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id=$1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	driver.objects[pendingKey] = data
	item, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user)
	return pendingKey, item, err
}

func TestCompleteSignedUploadStoresSanitizedBytes(t *testing.T) {
	pool := testdb.Open(t)
	driver := &signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	_, item, err := uploadSigned(t, store, driver, user, pngWithText(t))
	if err != nil {
		t.Fatalf("CompleteSignedUpload: %v", err)
	}
	stored := driver.objects[item.StorageKey]
	if len(stored) == 0 {
		t.Fatal("storage driver has no live object")
	}
	if bytes.Contains(stored, []byte(gpsMarker)) || scanPNGChunks(t, stored)["tEXt"] != 0 {
		t.Fatal("live PNG still has tEXt metadata")
	}
	sum := sha256.Sum256(stored)
	if item.Size != int64(len(stored)) || item.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("item size/checksum = %d %s, stored bytes = %d", item.Size, item.SHA256, len(stored))
	}
	var size int64
	var sha string
	if err := pool.QueryRow(t.Context(), `SELECT size,sha256 FROM media WHERE id=$1`, item.ID).Scan(&size, &sha); err != nil {
		t.Fatal(err)
	}
	if size != item.Size || sha != item.SHA256 {
		t.Fatalf("row size/checksum = %d %s, want %d %s", size, sha, item.Size, item.SHA256)
	}
}

func TestCompleteSignedUploadRejectsOversizedImageHeader(t *testing.T) {
	pool := testdb.Open(t)
	driver := &signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	pendingKey, item, err := uploadSigned(t, store, driver, user, pngHeader(20000, 20000))
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "image dimensions are too large" {
		t.Fatalf("CompleteSignedUpload = %+v, %T %v, want dimensions ValidationError", item, err, err)
	}
	if _, ok := driver.objects[pendingKey]; ok {
		t.Fatal("rejected pending object was not deleted")
	}
	if len(driver.objects) != 0 {
		t.Fatalf("objects left after rejection: %d", len(driver.objects))
	}
	var live int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media WHERE status='live'`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Fatalf("live rows after rejection = %d", live)
	}
}

func TestCompleteSignedUploadRejectsUndeclaredSize(t *testing.T) {
	pool := testdb.Open(t)
	driver := &signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	data := pngWithText(t)
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(data))-1, 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var pendingKey string
	if err := pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id=$1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	driver.objects[pendingKey] = data
	_, err = store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("CompleteSignedUpload error = %T %v, want ValidationError", err, err)
	}
	if len(driver.objects) != 0 {
		t.Fatalf("objects left after rejection: %d", len(driver.objects))
	}
}

// keyLogDriver remembers every key a Put has written, even after the key is
// deleted again.
type keyLogDriver struct {
	signingMemoryDriver
	written map[string]bool
}

func (d *keyLogDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if d.written[key] {
		return fmt.Errorf("put reuses %s", key)
	}
	d.written[key] = true
	return d.signingMemoryDriver.Put(ctx, key, r, size, mime)
}

// A failed completion wrote its bytes to a final key that was readable until the
// rollback, and the signed URL can upload different bytes before the retry. The
// retry must publish them under a key no attempt has used.
func TestCompleteSignedUploadRetryUsesANewKey(t *testing.T) {
	pool := testdb.Open(t)
	driver := &keyLogDriver{signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}, map[string]bool{}}
	fail := true
	notify := deploy.NotifierFunc(func(ctx context.Context, tx pgx.Tx, tags []string) error {
		if fail {
			return errors.New("notify failed")
		}
		return deploy.RecordTagsTx(ctx, tx, tags)
	})
	store := NewStore(pool, driver, notify, nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	body := pngWithText(t)
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(body)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var pendingKey string
	if err := pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id=$1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	driver.objects[pendingKey] = body
	if _, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user); err == nil {
		t.Fatal("first completion succeeded although the notifier failed")
	}

	fail = false
	item, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user)
	if err != nil {
		t.Fatalf("retried completion: %v", err)
	}
	if len(driver.written) != 2 || !driver.written[item.StorageKey] {
		t.Fatalf("written keys = %v, want two distinct keys ending with %s", driver.written, item.StorageKey)
	}
}
