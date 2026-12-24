package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type cleanupMemoryDriver struct {
	objects map[string]bool
	failKey string
}

func (d *cleanupMemoryDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return nil
}
func (d *cleanupMemoryDriver) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}
func (d *cleanupMemoryDriver) Delete(_ context.Context, key string) error {
	if key == d.failKey {
		return errors.New("storage unavailable")
	}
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

func TestCleanupPendingUploadsContinuesPastFailedDelete(t *testing.T) {
	pool := testdb.Open(t)
	user := testdb.User(t, pool, "author")
	stuckKey, goneKey := "2026/12/stuck-"+uuid.NewString()+".png", "2026/12/gone-"+uuid.NewString()+".png"
	driver := &cleanupMemoryDriver{objects: map[string]bool{stuckKey: true, goneKey: true}, failKey: stuckKey}
	insert := func(key string, created time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,created_at,status) VALUES ($1,$2,'x.png','image/png',1,'','x',$3,$4,'pending')`, id, key, user, created); err != nil {
			t.Fatal(err)
		}
		return id
	}
	stuck := insert(stuckKey, time.Now().UTC().Add(-50*time.Hour))
	gone := insert(goneKey, time.Now().UTC().Add(-49*time.Hour))

	if err := NewCleanupWorker(pool, driver).Work(t.Context(), nil); err == nil {
		t.Fatal("cleanup reported success, want the failed delete reported")
	}
	count := func(id uuid.UUID) int {
		var n int
		if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM media WHERE id=$1", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(gone) != 0 || driver.objects[goneKey] {
		t.Fatal("one failed delete stopped the rest of the batch")
	}
	if count(stuck) != 1 {
		t.Fatal("row of the object that failed to delete was removed")
	}
}

type listingCleanupDriver struct {
	cleanupMemoryDriver
	modified map[string]time.Time
}

func (d *listingCleanupDriver) List(_ context.Context, prefix, startAfter string, max int) ([]storage.ObjectInfo, error) {
	var keys []string
	for key := range d.objects {
		if strings.HasPrefix(key, prefix) && key > startAfter {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var out []storage.ObjectInfo
	for _, key := range keys[:min(len(keys), max)] {
		out = append(out, storage.ObjectInfo{Key: key, LastModified: d.modified[key]})
	}
	return out, nil
}

func TestCleanupSweepsPendingObjectsNotOwnedByAPendingRow(t *testing.T) {
	pool := testdb.Open(t)
	user := testdb.User(t, pool, "author")
	old := time.Now().Add(-time.Hour)
	driver := &listingCleanupDriver{
		cleanupMemoryDriver: cleanupMemoryDriver{objects: map[string]bool{
			"pending/2026/12/reput.png": true, "pending/2026/12/orphan.png": true,
			"pending/2026/12/fresh.png": true, "pending/2026/12/waiting.png": true,
			"pending/replace/old/2026/12/kept.png": true, "2026/12/reput.png": true,
		}},
		modified: map[string]time.Time{
			"pending/replace/old/2026/12/kept.png": old,
			"pending/2026/12/reput.png":            old, "pending/2026/12/orphan.png": old,
			"pending/2026/12/fresh.png": time.Now(), "pending/2026/12/waiting.png": old,
		},
	}
	insert := func(key, status string) {
		t.Helper()
		_, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,created_at,status) VALUES ($1,$2,'x.png','image/png',1,'','x',$3,$4,$5)`, uuid.New(), key, user, old, status)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("2026/12/reput.png", "live")
	insert("pending/2026/12/waiting.png", "pending")

	if err := NewCleanupWorker(pool, driver).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"pending/2026/12/reput.png":   false, // written again after completion
		"pending/2026/12/orphan.png":  false,
		"pending/2026/12/fresh.png":   true, // its grant may still be in use
		"pending/2026/12/waiting.png": true, // its pending row has not expired
		"2026/12/reput.png":           true,
		// a replace that could not check its end left it
		"pending/replace/old/2026/12/kept.png": true,
	} {
		if driver.objects[key] != want {
			t.Errorf("object %s exists = %v, want %v", key, driver.objects[key], want)
		}
	}
}

func TestCleanupSweepsPendingObjectsPastTheFirstPage(t *testing.T) {
	pool := testdb.Open(t)
	old := time.Now().Add(-time.Hour)
	driver := &listingCleanupDriver{
		cleanupMemoryDriver: cleanupMemoryDriver{objects: map[string]bool{}},
		modified:            map[string]time.Time{},
	}
	total := sweepPageSize*2 + 5
	for i := range total {
		key := fmt.Sprintf("pending/2026/12/orphan-%05d.png", i)
		driver.objects[key] = true
		driver.modified[key] = old
	}
	if err := NewCleanupWorker(pool, driver).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	left := 0
	for _, exists := range driver.objects {
		if exists {
			left++
		}
	}
	if left != 0 {
		t.Fatalf("%d of %d orphaned pending objects survived the sweep", left, total)
	}
}
