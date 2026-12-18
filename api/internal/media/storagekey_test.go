package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// writeOnceDriver fails a Put to a key that already holds bytes.
type writeOnceDriver struct{ memoryDriver }

func (d *writeOnceDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if _, ok := d.objects[key]; ok {
		return fmt.Errorf("put overwrites %s", key)
	}
	return d.memoryDriver.Put(ctx, key, r, size, mime)
}

// The front door caches resized images for a year by URL, so the bytes at a
// storage key must never change: the same file uploaded again gets a new key.
func TestUploadNeverReusesAStorageKey(t *testing.T) {
	pool := testdb.Open(t)
	driver := &writeOnceDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	body := pngWithText(t)

	first, err := store.Create(t.Context(), "photo.png", "", "", nil, bytes.NewReader(body), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	stored := bytes.Clone(driver.objects[first.StorageKey])
	second, err := store.Create(t.Context(), "photo.png", "", "", nil, bytes.NewReader(body), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if second.StorageKey == first.StorageKey {
		t.Fatalf("second upload reused key %s", first.StorageKey)
	}
	if !bytes.Equal(driver.objects[first.StorageKey], stored) {
		t.Fatal("second upload changed the first upload's bytes")
	}
}
