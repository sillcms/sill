package main

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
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

func TestLoadStartupConfigWarnsOnceWhenProductionAdminURLIsUnset(t *testing.T) {
	for _, tc := range []struct {
		name     string
		appEnv   string
		adminURL string
		want     int
	}{
		{name: "production without ADMIN_URL", appEnv: "production", want: 1},
		{name: "production with ADMIN_URL", appEnv: "production", adminURL: "https://admin.example.com", want: 0},
		{name: "development without ADMIN_URL", appEnv: "development", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			at := func(p string) string { return filepath.Join(root, p) }
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("APP_ENV", tc.appEnv)
			t.Setenv("ADMIN_URL", tc.adminURL)
			t.Setenv("MAIL_DRIVER", "")
			t.Setenv("MEDIA_DRIVER", "local")
			t.Setenv("MEDIA_DIR", at("media"))
			t.Setenv("STATIC_OUTPUT_DIR", at("site"))
			t.Setenv("WEB_DIR", at("web"))
			t.Setenv("BACKUP_DIR", at("backups"))
			t.Setenv("LOG_ARCHIVE_DIR", "")
			prevLog := slog.Default()
			t.Cleanup(func() { slog.SetDefault(prevLog) })
			var log bytes.Buffer
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))

			if _, err := loadStartupConfig(); err != nil {
				t.Fatalf("loadStartupConfig: %v", err)
			}
			const warning = "ADMIN_URL is not set; copied invite and password links point to http://localhost:5173"
			if got := strings.Count(log.String(), warning); got != tc.want {
				t.Fatalf("startup warnings for %q = %d, want %d; log %s", warning, got, tc.want, log.String())
			}
		})
	}
}
