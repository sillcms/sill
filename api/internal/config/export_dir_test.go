package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsExportDirInsidePublicDirs(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "media-link")
	if err := os.Symlink(media, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, mediaDriver, mediaDir, staticDir, exportDir, wantErr string
	}{
		{"same as media", "local", media, root + "/site", media, "MEDIA_DIR"},
		{"inside media", "local", media, root + "/site", media + "/exports", "MEDIA_DIR"},
		{"inside media through a symlink", "local", media, root + "/site", link + "/exports", "MEDIA_DIR"},
		{"media is a parent", "local", root, root + "/site", root + "/exports", "MEDIA_DIR"},
		{"inside static output", "local", media, root + "/site", root + "/site/exports", "STATIC_OUTPUT_DIR"},
		{"sibling of media", "local", media, root + "/site", root + "/exports", ""},
		{"similar prefix", "local", media, root + "/site", media + "-exports", ""},
		{"media on s3", "s3", root, root + "/site", root + "/exports", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("MEDIA_DRIVER", tc.mediaDriver)
			t.Setenv("MEDIA_S3_BUCKET", "b")
			t.Setenv("MEDIA_S3_ACCESS_KEY_ID", "k")
			t.Setenv("MEDIA_S3_SECRET_ACCESS_KEY", "s")
			t.Setenv("MEDIA_DIR", tc.mediaDir)
			t.Setenv("STATIC_OUTPUT_DIR", tc.staticDir)
			t.Setenv("EXPORT_DIR", tc.exportDir)
			_, err := Load()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "EXPORT_DIR must not be "+tc.wantErr) {
				t.Fatalf("Load err = %v, want EXPORT_DIR inside %s refused", err, tc.wantErr)
			}
		})
	}
}
