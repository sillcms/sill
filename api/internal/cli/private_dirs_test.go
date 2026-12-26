package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"gocms/api/internal/testdb"
)

func TestEntriesListDoesNotOpenDirectorySettings(t *testing.T) {
	_ = testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	t.Setenv("MEDIA_DRIVER", "local")
	dangling := filepath.Join(t.TempDir(), "dangling")
	if err := os.Symlink(dangling+"-target", dangling); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MEDIA_DIR", "STATIC_OUTPUT_DIR", "WEB_DIR", "BACKUP_DIR", "EXPORT_DIR", "LOG_ARCHIVE_DIR"} {
		t.Setenv(name, dangling)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("entries list code = %d, stderr %q", code, stderr.String())
	}
}
