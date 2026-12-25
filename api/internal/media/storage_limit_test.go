package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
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
	var stalled atomic.Bool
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
		stalled.Store(true)
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		if !stalled.Load() {
			t.Error("the work ended before it reached the stalled bucket")
		}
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
	setStorageWorkLimit(t, 300*time.Millisecond, 3*time.Second)
}

func setStorageWorkLimit(t *testing.T, work, cleanup time.Duration) {
	t.Helper()
	beforeWork, beforeCleanup := storageWorkLimit, storageCleanupLimit
	storageWorkLimit, storageCleanupLimit = work, cleanup
	t.Cleanup(func() { storageWorkLimit, storageCleanupLimit = beforeWork, beforeCleanup })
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
		_, err := store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 3, 2, 120)), 1<<20, user)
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
	id, pendingKey := pendingUpload(t, store, pool, driver.objects, user)
	if _, err := store.CompleteSignedUpload(t.Context(), id, 1<<20, user); err == nil {
		t.Fatal("completed although the write ran out of time")
	}
	if _, ok := driver.objects[pendingKey]; !ok || len(driver.objects) != 1 {
		t.Fatalf("%d objects left, pending one kept = %v; want only the pending one", len(driver.objects), ok)
	}
}

// neverAnswers holds every Delete, and with holdPut every Put too, until the
// caller gives up.
type neverAnswers struct {
	signingMemoryDriver
	holdPut bool
	deletes atomic.Int32
}

func (d *neverAnswers) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if d.holdPut {
		<-ctx.Done()
		return ctx.Err()
	}
	return d.signingMemoryDriver.Put(ctx, key, r, size, mime)
}

func (d *neverAnswers) Delete(ctx context.Context, _ string) error {
	d.deletes.Add(1)
	<-ctx.Done()
	return ctx.Err()
}

func TestCompleteSignedUploadGivesUpOnAStalledDelete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		holdPut bool
	}{{"after a stalled write", true}, {"after the upload is live", false}} {
		t.Run(tc.name, func(t *testing.T) {
			shortStorageWorkLimit(t)
			pool := testdb.Open(t)
			driver := &neverAnswers{signingMemoryDriver: signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}, holdPut: tc.holdPut}
			store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
			user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
			id, _ := pendingUpload(t, store, pool, driver.objects, user)
			done := make(chan error, 1)
			go func() {
				_, err := store.CompleteSignedUpload(t.Context(), id, 1<<20, user)
				done <- err
			}()
			select {
			case err := <-done:
				if (err != nil) != tc.holdPut {
					t.Fatalf("CompleteSignedUpload: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("still waiting 5s after the delete stalled")
			}
			if n := driver.deletes.Load(); n != 1 {
				t.Errorf("%d deletes reached storage, want 1", n)
			}
		})
	}
}

// pendingUpload creates a signed upload whose file has arrived, and returns
// its id and storage key.
func pendingUpload(t *testing.T, store *Store, pool *pgxpool.Pool, objects map[string][]byte, user *auth.User) (uuid.UUID, string) {
	t.Helper()
	body := pngOf(t, 2, 2, 80)
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(body)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	if err := pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id = $1`, grant.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	objects[key] = body
	return grant.ID, key
}

// loseCommitAnswers makes a commit that changed media take longer than a work
// limit of 2 seconds and work all the same: pgx asks PostgreSQL to cancel it,
// and the trigger ignores that.
func loseCommitAnswers(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_slow_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			BEGIN
				BEGIN
					PERFORM pg_sleep(3);
				EXCEPTION WHEN query_canceled THEN
					PERFORM pg_sleep(0.5);
				END;
			-- pgx can ask twice, and the second can arrive before the second sleep starts.
			EXCEPTION WHEN query_canceled THEN
				NULL;
			END;
			RETURN NULL;
		END $$;
		DROP TRIGGER IF EXISTS test_slow_commit ON media;
		CREATE CONSTRAINT TRIGGER test_slow_commit AFTER UPDATE ON media DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION test_slow_commit()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_slow_commit() CASCADE`); err != nil {
			t.Error(err)
		}
	})
}

func TestCompleteSignedUploadKeepsTheFileWhenTheCommitAnswerIsLost(t *testing.T) {
	setStorageWorkLimit(t, 2*time.Second, 3*time.Second)
	pool := testdb.Open(t)
	loseCommitAnswers(t, pool)
	driver := &signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	id, pendingKey := pendingUpload(t, store, pool, driver.objects, user)

	item, err := store.CompleteSignedUpload(t.Context(), id, 1<<20, user)
	var status, key string
	// FOR SHARE waits for a commit that is still running.
	if err := pool.QueryRow(t.Context(), `SELECT status, storage_key FROM media WHERE id = $1 FOR SHARE`, id).Scan(&status, &key); err != nil {
		t.Fatal(err)
	}
	if status != "live" {
		t.Fatalf("status = %q, want the commit to have worked", status)
	}
	if _, ok := driver.objects[key]; !ok {
		t.Error("the live row's file was deleted")
	}
	if err != nil || item.ID != id || item.StorageKey != key {
		t.Errorf("item %s at %q, err %v; want the completed upload at %q", item.ID, item.StorageKey, err, key)
	}
	if _, ok := driver.objects[pendingKey]; ok {
		t.Error("the pending file was kept after the upload went live")
	}
}
