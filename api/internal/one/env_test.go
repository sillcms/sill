package one

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareEnvironmentRequiresSiteAndAdminURLsWithAnExample(t *testing.T) {
	_, err := PrepareEnvironment([]string{}, t.TempDir())
	if err == nil {
		t.Fatal("PrepareEnvironment accepted missing SITE_URL and ADMIN_URL")
	}
	for _, want := range []string{"SITE_URL", "ADMIN_URL", "https://www.example.com", "https://admin.example.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestPrepareEnvironmentDefaultsAndInternalAddresses(t *testing.T) {
	dataDir := t.TempDir()
	got, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
	}, dataDir)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	want := map[string]string{
		"APP_ENV":              "production",
		"PUBLISHERS":           "cache,static",
		"SITE_RENDER_MODE":     "live",
		"DATABASE_URL":         "postgres://cms@/cms?host=" + filepath.Join(dataDir, "postgres-run") + "&sslmode=disable",
		"LISTEN_ADDR":          "127.0.0.1:8795",
		"SITE_LISTEN_ADDR":     ":8080",
		"RENDER_ORIGIN_URL":    "http://127.0.0.1:4321",
		"CMS_API_URL":          "http://127.0.0.1:8795",
		"CMS_MEDIA_URL":        "http://127.0.0.1:8080",
		"TRUSTED_PROXIES":      "127.0.0.1/32",
		"MEDIA_DIR":            filepath.Join(dataDir, "media"),
		"STATIC_OUTPUT_DIR":    filepath.Join(dataDir, "site"),
		"BACKUP_DIR":           filepath.Join(dataDir, "backups"),
		"EXPORT_DIR":           filepath.Join(dataDir, "exports"),
		"WEB_DIR":              "/opt/sill/web",
		"STATIC_BUILD_CMD":     "bun run build",
		"STATIC_BUILD_TIMEOUT": "10m",
	}
	for key, value := range want {
		if gotValue := envValue(got, key); gotValue != value {
			t.Errorf("%s = %q, want %q", key, gotValue, value)
		}
	}
}
