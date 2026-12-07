package media

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

type cleanupMemoryDriver struct{ objects map[string]bool }

func (d *cleanupMemoryDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return nil
}
func (d *cleanupMemoryDriver) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}
func (d *cleanupMemoryDriver) Delete(_ context.Context, key string) error {
	delete(d.objects, key)
	return nil
}

func TestCleanupPendingUploadsRemovesOnlyExpiredPendingRows(t *testing.T) {
	pool := testdb.Open(t)
	user := testdb.User(t, pool, "author")
	driver := &cleanupMemoryDriver{objects: map[string]bool{
		"2026/12/old.png": true, "2026/12/recent.png": true, "2026/12/live.png": true,
	}}
	insert := func(key, status string, created time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,created_at,status) VALUES ($1,$2,'x.png','image/png',1,'','x',$3,$4,$5)`, id, key, user, created, status)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := insert("2026/12/old.png", "pending", time.Now().UTC().Add(-25*time.Hour))
	recent := insert("2026/12/recent.png", "pending", time.Now().UTC().Add(-time.Hour))
	live := insert("2026/12/live.png", "live", time.Now().UTC().Add(-25*time.Hour))

	worker := NewCleanupWorker(pool, driver)
	if err := worker.Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	exists := func(id uuid.UUID) bool {
		var one int
		if err := pool.QueryRow(t.Context(), "SELECT 1 FROM media WHERE id=$1", id).Scan(&one); err != nil {
			return false
		}
		return true
	}
	if exists(old) || driver.objects["2026/12/old.png"] {
		t.Fatalf("expired pending row/object still exists: row %v object %v", exists(old), driver.objects["2026/12/old.png"])
	}
	if !exists(recent) || !driver.objects["2026/12/recent.png"] {
		t.Fatal("recent pending upload was removed")
	}
	if !exists(live) || !driver.objects["2026/12/live.png"] {
		t.Fatal("live media was removed")
	}
}
