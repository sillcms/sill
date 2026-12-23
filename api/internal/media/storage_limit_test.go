package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// stallingBucket is an S3 server that sends half of object's body, or reads
// none of an upload's, and then goes silent until the client gives up.
func stallingBucket(t *testing.T, object []byte) *storage.S3 {
	t.Helper()
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead, http.MethodGet:
			w.Header().Set("Content-Length", strconv.Itoa(len(object)))
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("ETag", `"object"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			if r.Method == http.MethodHead {
				return
			}
			_, _ = w.Write(object[:len(object)/2])
			w.(http.Flusher).Flush()
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(stop)
		server.CloseClientConnections()
		server.Close()
	})
	driver, err := storage.NewS3(storage.S3Config{
		Endpoint: server.URL, Region: "us-east-1", Bucket: "media", AccessKeyID: "id", SecretAccessKey: "secret", PathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func shortStorageWorkLimit(t *testing.T) {
	t.Helper()
	before := storageWorkLimit
	storageWorkLimit = 300 * time.Millisecond
	t.Cleanup(func() { storageWorkLimit = before })
}

// expectReleased runs work against a stalled bucket and checks that it fails
// in time and leaves the row unlocked and the pool's connections free.
func expectReleased(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, work func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- work() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("work against a stalled bucket succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still holding the transaction 5s after storage stalled")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatalf("row still locked: %v", err)
	}
	if n := pool.Stat().AcquiredConns(); n != 0 {
		t.Fatalf("%d connections still in use, want 0", n)
	}
}

func TestCompleteSignedUploadGivesUpOnAStalledRead(t *testing.T) {
	shortStorageWorkLimit(t)
	pool := testdb.Open(t)
	body := pngOf(t, 64, 64, 80)
	store := NewStore(pool, stallingBucket(t, body), deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(body)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	expectReleased(t, pool, grant.ID, func() error {
		_, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user)
		return err
	})
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM media WHERE id = $1`, grant.ID).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("status = %q, err %v; want pending, so the upload can be completed again", status, err)
	}
}

func TestReplaceGivesUpOnAStalledWrite(t *testing.T) {
	shortStorageWorkLimit(t)
	pool := testdb.Open(t)
	memory := &memoryDriver{objects: map[string][]byte{}}
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := NewStore(pool, memory, deploy.NotifierFunc(deploy.RecordTagsTx), nil).
		Create(t.Context(), "photo.png", "", "", nil, bytes.NewReader(pngOf(t, 2, 2, 80)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(pool, stallingBucket(t, nil), deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	expectReleased(t, pool, item.ID, func() error {
		_, err := store.Replace(t.Context(), item.ID, bytes.NewReader(pngOf(t, 3, 2, 120)), 1<<20, user)
		return err
	})
}

// storesThenFails keeps the bytes of a Put whose answer never arrives.
type storesThenFails struct{ signingMemoryDriver }

func (d *storesThenFails) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if err := d.signingMemoryDriver.Put(ctx, key, r, size, mime); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func (d *storesThenFails) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.signingMemoryDriver.Delete(ctx, key)
}

func TestCompleteSignedUploadRemovesAFileStoredAsTimeRanOut(t *testing.T) {
	shortStorageWorkLimit(t)
	pool := testdb.Open(t)
	driver := &storesThenFails{signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	body := pngOf(t, 2, 2, 80)
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(body)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var pendingKey string
	if err := pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id = $1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	driver.objects[pendingKey] = body
	if _, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user); err == nil {
		t.Fatal("completed although the write ran out of time")
	}
	if _, ok := driver.objects[pendingKey]; !ok || len(driver.objects) != 1 {
		t.Fatalf("%d objects left, pending one kept = %v; want only the pending one", len(driver.objects), ok)
	}
}
