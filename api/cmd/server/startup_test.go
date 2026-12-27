package main

import (
	"path/filepath"
	"testing"
)

func TestLoadStartupConfigChecksPrivateDirs(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", at("media"))
	t.Setenv("STATIC_OUTPUT_DIR", at("site"))
	t.Setenv("WEB_DIR", at("web"))
	t.Setenv("BACKUP_DIR", at("media/backups"))
	t.Setenv("LOG_ARCHIVE_DIR", "")

	if _, err := loadStartupConfig(); err == nil || err.Error() != "BACKUP_DIR and its backups directory must not be inside MEDIA_DIR, STATIC_OUTPUT_DIR or WEB_DIR, which are served publicly" {
		t.Fatalf("loadStartupConfig err = %v, want the public-directory refusal", err)
	}
}
