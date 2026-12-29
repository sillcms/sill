package one

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckPostgreSQLVersionRefusesAnotherMajor(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("16\n"), 0o600); err != nil {
		t.Fatalf("write PG_VERSION: %v", err)
	}

	err := CheckPostgreSQLVersion(dir, "17")
	if err == nil {
		t.Fatal("CheckPostgreSQLVersion accepted a PostgreSQL 16 data directory")
	}
	if !strings.Contains(err.Error(), "backup") || !strings.Contains(err.Error(), "16") || !strings.Contains(err.Error(), "17") {
		t.Fatalf("error = %q, want it to name both versions and the backup path", err)
	}
}
