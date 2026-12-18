package sitecache

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// signingDriver is an in-memory S3 stand-in that signs browser uploads.
type signingDriver struct{ objects map[string][]byte }

func (d *signingDriver) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	d.objects[key] = data
	return nil
}

func (d *signingDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := d.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (d *signingDriver) Delete(_ context.Context, key string) error {
	delete(d.objects, key)
	return nil
}

func (d *signingDriver) Stat(_ context.Context, key string) (storage.ObjectInfo, error) {
	data, ok := d.objects[key]
	if !ok {
		return storage.ObjectInfo{}, storage.ErrNotFound
	}
	return storage.ObjectInfo{Size: int64(len(data))}, nil
}

func (d *signingDriver) PresignPut(_ context.Context, key, mime string, _ int64, expires time.Duration) (storage.SignedPut, error) {
	return storage.SignedPut{URL: "https://uploads.example.test/" + key, Method: http.MethodPut, Headers: map[string]string{"Content-Type": mime}, ExpiresAt: time.Now().Add(expires)}, nil
}

// Every purge for a media item sends media:<id>, so the front door must read
// that same tag from a signed upload's final key, including after a retried
// completion.
func TestSignedUploadKeyCarriesTheMediaTag(t *testing.T) {
	pool := testdb.Open(t)
	driver := &signingDriver{objects: map[string][]byte{}}
	fail := true
	notify := deploy.NotifierFunc(func(ctx context.Context, tx pgx.Tx, tags []string) error {
		if fail {
			return errors.New("notify failed")
		}
		return deploy.RecordTagsTx(ctx, tx, tags)
	})
	store := media.NewStore(pool, driver, notify, testdb.Jobs(t, pool))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	body := buf.Bytes()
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

	if name := path.Base(item.StorageKey); strings.TrimSuffix(name, path.Ext(name)) != item.ID.String() {
		t.Fatalf("final key %q: file name is not the media id %s", item.StorageKey, item.ID)
	}
	want := "media:" + item.ID.String()
	if got := mediaTag(item.URL); got != want {
		t.Fatalf("mediaTag(%q) = %q, want %q", item.URL, got, want)
	}
	const base = "https://media.example.com/"
	if got := mediaTag(base + item.StorageKey); got != want {
		t.Fatalf("mediaTag of the public href = %q, want %q", got, want)
	}
	if !imageHref(item.URL, base) || !imageHref(base+item.StorageKey, base) {
		t.Fatalf("imageHref refuses the completed upload %q", item.URL)
	}
}
