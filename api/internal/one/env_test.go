package one

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareEnvironmentRequiresSiteAndAdminURLsWithAnExample(t *testing.T) {
	_, err := PrepareEnvironment([]string{}, t.TempDir(), io.Discard)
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
	}, dataDir, io.Discard)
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
		"STATIC_BUILD_CMD":     "/usr/local/bin/sill-one-static-build",
		"STATIC_BUILD_TIMEOUT": "10m",
	}
	for key, value := range want {
		if gotValue := envValue(got, key); gotValue != value {
			t.Errorf("%s = %q, want %q", key, gotValue, value)
		}
	}
}

func TestPrepareEnvironmentAddsLoopbackToOperatorTrustedProxies(t *testing.T) {
	got, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"TRUSTED_PROXIES=192.0.2.1/32",
	}, t.TempDir(), io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if value := envValue(got, "TRUSTED_PROXIES"); value != "192.0.2.1/32,127.0.0.1/32" {
		t.Fatalf("TRUSTED_PROXIES = %q, want the operator proxy followed by loopback", value)
	}
	if value := envValue(got, "ONE_OPERATOR_TRUSTED_PROXIES"); value != "192.0.2.1/32" {
		t.Fatalf("ONE_OPERATOR_TRUSTED_PROXIES = %q, want only the operator proxy", value)
	}
}

func TestPrepareEnvironmentGeneratesTheSessionKeyInsideData(t *testing.T) {
	dataDir := t.TempDir()
	got, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	key := envValue(got, "SESSION_ENCRYPTION_KEY")
	if len(key) != 64 {
		t.Fatalf("SESSION_ENCRYPTION_KEY length = %d, want 64 hex characters", len(key))
	}
	secretsDir := filepath.Join(dataDir, "secrets")
	dirInfo, err := os.Stat(secretsDir)
	if err != nil {
		t.Fatalf("secrets directory: %v", err)
	}
	if gotMode := dirInfo.Mode().Perm(); gotMode != 0o700 {
		t.Errorf("secrets directory mode = %o, want 700", gotMode)
	}
	keyPath := filepath.Join(secretsDir, "SESSION_ENCRYPTION_KEY")
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read session key: %v", err)
	}
	if string(raw) != key {
		t.Errorf("stored session key does not match the environment key")
	}
	fileInfo, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("session key file: %v", err)
	}
	if gotMode := fileInfo.Mode().Perm(); gotMode != 0o600 {
		t.Errorf("session key file mode = %o, want 600", gotMode)
	}

	again, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment again: %v", err)
	}
	if envValue(again, "SESSION_ENCRYPTION_KEY") != key {
		t.Error("PrepareEnvironment generated a new key instead of reading the stored one")
	}
}

func TestPrepareEnvironmentReadsSecretFilesAndEnvironmentWins(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.Mkdir(secretsDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	secretPath := filepath.Join(secretsDir, "SMTP_PASSWORD")
	if err := os.WriteFile(secretPath, []byte("file-password\n"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	got, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if value := envValue(got, "SMTP_PASSWORD"); value != "file-password" {
		t.Fatalf("SMTP_PASSWORD = %q, want the file value", value)
	}
	info, err := os.Stat(secretPath)
	if err != nil {
		t.Fatalf("stat secret: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("secret file mode = %o, want 600", mode)
	}

	got, err = PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"SMTP_PASSWORD=environment-password",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment with environment secret: %v", err)
	}
	if value := envValue(got, "SMTP_PASSWORD"); value != "environment-password" {
		t.Fatalf("SMTP_PASSWORD = %q, want the environment to win", value)
	}
}

func TestPrepareEnvironmentReadsTheCloudflareTokenSecretFile(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "CLOUDFLARE_API_TOKEN"), []byte("cloudflare-file-token\n"), 0o600); err != nil {
		t.Fatalf("write Cloudflare token secret: %v", err)
	}

	got, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if value := envValue(got, "CLOUDFLARE_API_TOKEN"); value != "cloudflare-file-token" {
		t.Fatalf("CLOUDFLARE_API_TOKEN = %q, want the file value", value)
	}
}

func TestPrepareEnvironmentSecuresAnExistingSecretsDirectory(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.Mkdir(secretsDir, 0o755); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	if err := os.Chmod(secretsDir, 0o755); err != nil {
		t.Fatalf("open secrets directory permissions: %v", err)
	}
	_, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"SESSION_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	info, err := os.Stat(secretsDir)
	if err != nil {
		t.Fatalf("stat secrets: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("secrets directory mode = %o, want 700", mode)
	}
}

func TestPrepareEnvironmentReadsFurtherOIDCSecretFiles(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "OIDC_TEAM_EU_CLIENT_SECRET"), []byte("oidc-file-secret"), 0o644); err != nil {
		t.Fatalf("write oidc secret: %v", err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "PATH"), []byte("/bad"), 0o644); err != nil {
		t.Fatalf("write path file: %v", err)
	}

	env, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"PATH=/bin",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if got := envValue(env, "OIDC_TEAM_EU_CLIENT_SECRET"); got != "oidc-file-secret" {
		t.Errorf("OIDC_TEAM_EU_CLIENT_SECRET = %q, want the secret file", got)
	}
	if got := envValue(env, "PATH"); got != "/bin" {
		t.Errorf("PATH = %q, want the process environment", got)
	}
}

func TestPrepareEnvironmentSecuresASecretFileTheEnvironmentOverrides(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	file := filepath.Join(secretsDir, "SMTP_PASSWORD")
	if err := os.WriteFile(file, []byte("file-secret"), 0o644); err != nil {
		t.Fatalf("write smtp secret: %v", err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatalf("chmod smtp secret: %v", err)
	}

	_, err := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"SMTP_PASSWORD=environment-secret",
	}, dataDir, io.Discard)
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat smtp secret: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("smtp secret file mode = %o, want 600", got)
	}
}

func TestPrepareEnvironmentLogsWhenEnvironmentSessionKeyOverridesADifferentFile(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "SESSION_ENCRYPTION_KEY"), []byte("file-secret-value"), 0o600); err != nil {
		t.Fatalf("write session key file: %v", err)
	}

	var logBuffer bytes.Buffer
	got, prepareErr := PrepareEnvironment([]string{
		"SITE_URL=https://www.example.com",
		"ADMIN_URL=https://admin.example.com",
		"SESSION_ENCRYPTION_KEY=environment-secret-value",
	}, dataDir, &logBuffer)
	logBytes := logBuffer.Bytes()
	if prepareErr != nil {
		t.Fatalf("PrepareEnvironment: %v", prepareErr)
	}
	if value := envValue(got, "SESSION_ENCRYPTION_KEY"); value != "environment-secret-value" {
		t.Fatalf("SESSION_ENCRYPTION_KEY = %q, want the environment to win", value)
	}
	logOutput := string(logBytes)
	if strings.Count(strings.TrimSpace(logOutput), "\n") != 0 || strings.TrimSpace(logOutput) == "" {
		t.Fatalf("log lines = %q, want exactly one", logOutput)
	}
	if !strings.Contains(logOutput, "SESSION_ENCRYPTION_KEY") || !strings.Contains(logOutput, "environment") || !strings.Contains(logOutput, "overrides") {
		t.Fatalf("log line = %q, want it to say the environment key overrides the file", logOutput)
	}
	for _, secret := range []string{"file-secret-value", "environment-secret-value"} {
		if strings.Contains(logOutput, secret) {
			t.Fatalf("log line contains a secret value: %q", logOutput)
		}
	}
}

func TestPrepareEnvironmentStopsWhenTheDatabaseHasLostItsKey(t *testing.T) {
	for name, keyFile := range map[string]*string{"missing": nil, "empty": new(string)} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			keyPath := filepath.Join(dataDir, "secrets", "SESSION_ENCRYPTION_KEY")
			for _, dir := range []string{"secrets", "postgres"} {
				if err := os.MkdirAll(filepath.Join(dataDir, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dataDir, "postgres", "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if keyFile != nil {
				if err := os.WriteFile(keyPath, []byte(*keyFile), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := PrepareEnvironment([]string{"SITE_URL=https://www.example.com", "ADMIN_URL=https://admin.example.com"}, dataDir, io.Discard)
			if err == nil {
				t.Fatal("PrepareEnvironment made a new key for an existing database")
			}
			for _, want := range []string{keyPath, "put the old key back"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to say %q", err, want)
				}
			}
			if raw, _ := os.ReadFile(keyPath); len(raw) != 0 {
				t.Errorf("key file holds %d bytes, want no new key", len(raw))
			}
		})
	}
}

// A second name for the empty key file shows whether the key was written into
// it or into a new file renamed over it.
func TestPrepareEnvironmentReplacesTheKeyFileWhole(t *testing.T) {
	dataDir := t.TempDir()
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(secretsDir, "SESSION_ENCRYPTION_KEY")
	if err := os.WriteFile(keyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(t.TempDir(), "old")
	if err := os.Link(keyPath, old); err != nil {
		t.Fatal(err)
	}

	if _, err := PrepareEnvironment([]string{"SITE_URL=https://www.example.com", "ADMIN_URL=https://admin.example.com"}, dataDir, io.Discard); err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if raw, err := os.ReadFile(old); err != nil || len(raw) != 0 {
		t.Errorf("old file holds %d bytes (%v), want the key written to a new file", len(raw), err)
	}
	info, err := os.Stat(keyPath)
	if err != nil || info.Size() != 64 || info.Mode().Perm() != 0o600 {
		t.Errorf("key file = %v (%v), want 64 bytes at 0600", info, err)
	}
	entries, err := os.ReadDir(secretsDir)
	if err != nil || len(entries) != 1 {
		t.Errorf("secrets directory = %v (%v), want only the key", entries, err)
	}
}
