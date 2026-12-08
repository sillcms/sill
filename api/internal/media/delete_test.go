package media

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestDeleteRemovesTheKeyTheRowHasWhenDeleted(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{"pending/2026/12/a.png": {1}, "2026/12/a.png": {1}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'pending/2026/12/a.png','a.png','image/png',1,'','x',$2,'pending')`, id, userID); err != nil {
		t.Fatal(err)
	}

	// A completion holds the row while it moves the object to its final key.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), `UPDATE media SET storage_key='2026/12/a.png', status='live' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Delete never waited for the completion's row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := driver.objects["2026/12/a.png"]; ok {
		t.Fatal("the live object of the deleted row is still stored")
	}
}
