package media

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

type slowPutSigningDriver struct {
	signingMemoryDriver
	delay time.Duration
}

func (d *slowPutSigningDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	time.Sleep(d.delay)
	return d.signingMemoryDriver.Put(ctx, key, r, size, mime)
}

func TestCompleteSignedUploadOutlivesTheIdleInTransactionTimeout(t *testing.T) {
	pool := testdb.OpenWithParam(t, testdb.Open(t), "idle_in_transaction_session_timeout", "200")
	driver := &slowPutSigningDriver{
		signingMemoryDriver: signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}},
		delay:               600 * time.Millisecond,
	}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	body := pngOf(t, 2, 2, 80)
	grant, err := store.CreateSignedUpload(t.Context(), "photo.png", "image/png", nil, int64(len(body)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var pendingKey string
	if err := pool.QueryRow(t.Context(), `SELECT storage_key FROM media WHERE id=$1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	driver.objects[pendingKey] = body

	item, err := store.CompleteSignedUpload(t.Context(), grant.ID, 1<<20, user)
	if err != nil {
		t.Fatalf("CompleteSignedUpload: %v", err)
	}
	var status, key string
	if err := pool.QueryRow(t.Context(), `SELECT status, storage_key FROM media WHERE id=$1`, item.ID).Scan(&status, &key); err != nil {
		t.Fatal(err)
	}
	if status != "live" || key != item.StorageKey {
		t.Fatalf("media row = %s at %s, want live at %s", status, key, item.StorageKey)
	}
}

func TestReplaceOutlivesTheIdleInTransactionTimeout(t *testing.T) {
	pool := testdb.OpenWithParam(t, testdb.Open(t), "idle_in_transaction_session_timeout", "200")
	driver := &slowPutSigningDriver{
		signingMemoryDriver: signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}},
	}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "photo.png", "", "", nil, bytes.NewReader(pngOf(t, 2, 2, 80)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	driver.delay = 600 * time.Millisecond

	replaced, err := store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 3, 2, 120)), 1<<20, user)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	var sha string
	if err := pool.QueryRow(t.Context(), `SELECT sha256 FROM media WHERE id=$1`, item.ID).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if sha != replaced.SHA256 {
		t.Fatalf("row sha256 = %s, want the replacement's %s", sha, replaced.SHA256)
	}
}

type slowDeleteCleanupDriver struct {
	cleanupMemoryDriver
	delay time.Duration
}

func (d *slowDeleteCleanupDriver) Delete(ctx context.Context, key string) error {
	time.Sleep(d.delay)
	return d.cleanupMemoryDriver.Delete(ctx, key)
}

func TestCleanupPendingUploadsOutlivesTheIdleInTransactionTimeout(t *testing.T) {
	pool := testdb.OpenWithParam(t, testdb.Open(t), "idle_in_transaction_session_timeout", "200")
	key := "pending/2026/12/slow.png"
	driver := &slowDeleteCleanupDriver{
		cleanupMemoryDriver: cleanupMemoryDriver{objects: map[string]bool{key: true}},
		delay:               600 * time.Millisecond,
	}
	user := testdb.User(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,created_at,status)
		VALUES (gen_random_uuid(),$1,'slow.png','image/png',1,'','x',$2,now() - interval '25 hours','pending')`, key, user); err != nil {
		t.Fatal(err)
	}

	if err := NewCleanupWorker(pool, driver, &testdb.Notifier{}, nil).Work(t.Context(), nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media WHERE storage_key=$1`, key).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || driver.objects[key] {
		t.Fatalf("expired pending upload remains: %d rows, object %v", rows, driver.objects[key])
	}
}
