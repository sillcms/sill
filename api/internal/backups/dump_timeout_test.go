package backups

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/db"
)

// TestDumpOutlivesTheIdleInTransactionTimeout makes pg_dump slower than the
// timeout: the transaction that exported the snapshot sits idle meanwhile.
func TestDumpOutlivesTheIdleInTransactionTimeout(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	real, err := exec.LookPath("pg_dump")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pg_dump"), []byte("#!/bin/sh\nsleep 1\nexec '"+real+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	u, err := url.Parse(pool.Config().ConnString())
	if err != nil {
		t.Fatal("parse test database URL")
	}
	q := u.Query()
	q.Set("idle_in_transaction_session_timeout", "200")
	u.RawQuery = q.Encode()
	if s.pool, err = db.Open(t.Context(), u.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.pool.Close)

	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, id); err != nil {
		t.Fatal(err)
	}
	if err := runBackup(t.Context(), s, id); err != nil {
		t.Fatalf("backup: %v", err)
	}
}
