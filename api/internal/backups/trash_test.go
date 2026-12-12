package backups

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_restore", "psql"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}

// listsMarker reports whether a dump's table of contents names the trash
// restore marker.
func listsMarker(t *testing.T, dump string) bool {
	t.Helper()
	toc, err := runTool(t.Context(), os.Environ(), "pg_restore", "--list", dump)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(toc, content.RestoreMarkerTable)
}

// A restore with --clean drops and recreates every table in the dump, so a
// dump holding the marker table would wipe the marker a restore just wrote.
func TestBackupDumpLeavesOutRestoreMarker(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	if err := content.MarkRestore(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	key, _, _, counts, err := s.dump(t.Context(), uuid.New())
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	if _, ok := counts["public."+content.RestoreMarkerTable]; ok {
		t.Error("table counts include the marker, so a drill would report it missing")
	}
	r, err := s.driver.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	path := filepath.Join(t.TempDir(), "site.dump")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(f, r); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if listsMarker(t, path) {
		t.Error("the backup dump contains the trash restore marker table")
	}
}
