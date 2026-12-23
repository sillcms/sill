package backups

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type slowDeleteStorage struct {
	storage.Driver
	delay time.Duration
}

func (d *slowDeleteStorage) Delete(ctx context.Context, key string) error {
	time.Sleep(d.delay)
	return d.Driver.Delete(ctx, key)
}

func TestBackupDeleteOutlivesTheIdleInTransactionTimeout(t *testing.T) {
	s, pool, _ := newTestStore(t)
	pool = testdb.OpenWithParam(t, pool, "idle_in_transaction_session_timeout", "200")
	s.pool = pool
	id := uuid.New()
	key := "backups/" + id.String() + ".dump"
	payload := []byte("backup")
	if err := s.driver.Put(t.Context(), key, bytes.NewReader(payload), int64(len(payload)), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status, file_key, finished_at, expires_at)
		VALUES ($1, 'manual', 'succeeded', $2, now(), now() + interval '1 day')`, id, key); err != nil {
		t.Fatal(err)
	}
	s.driver = &slowDeleteStorage{Driver: s.driver, delay: 600 * time.Millisecond}

	if err := s.Delete(t.Context(), id); err != nil {
		t.Fatalf("delete backup: %v", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM backups WHERE id=$1`, id).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("backup rows after delete = %d, want 0", rows)
	}
}
