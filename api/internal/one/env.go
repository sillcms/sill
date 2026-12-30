package one

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PrepareEnvironment validates operator settings and returns the environment
// the container's programs run with.
func PrepareEnvironment(environ []string, dataDir string, stderr io.Writer) ([]string, error) {
	if envValue(environ, "SITE_URL") == "" || envValue(environ, "ADMIN_URL") == "" {
		return nil, errors.New("SITE_URL and ADMIN_URL are required, for example SITE_URL=https://www.example.com ADMIN_URL=https://admin.example.com")
	}
	environ, err := secretFiles(environ, dataDir, stderr)
	if err != nil {
		return nil, err
	}
	out := mergeEnv(environ, []string{
		"DATABASE_URL=postgres://cms@/cms?host=" + filepath.Join(dataDir, "postgres-run") + "&sslmode=disable",
		"LISTEN_ADDR=127.0.0.1:8795",
		"SITE_LISTEN_ADDR=:8080",
		"RENDER_ORIGIN_URL=http://127.0.0.1:4321",
		"CMS_API_URL=http://127.0.0.1:8795",
		"CMS_MEDIA_URL=http://127.0.0.1:8080",
		"MEDIA_DIR=" + filepath.Join(dataDir, "media"),
		"STATIC_OUTPUT_DIR=" + filepath.Join(dataDir, "site"),
		"BACKUP_DIR=" + filepath.Join(dataDir, "backups"),
		"EXPORT_DIR=" + filepath.Join(dataDir, "exports"),
		"WEB_DIR=/opt/sill/web",
	})
	operatorTrustedProxies := envValue(out, "TRUSTED_PROXIES")
	out = mergeEnv(out, []string{
		"ONE_OPERATOR_TRUSTED_PROXIES=" + operatorTrustedProxies,
		"TRUSTED_PROXIES=" + withLoopbackTrustedProxy(operatorTrustedProxies),
	})
	if envValue(out, "APP_ENV") == "" {
		out = mergeEnv(out, []string{"APP_ENV=production"})
	}
	if envValue(out, "PUBLISHERS") == "" {
		out = mergeEnv(out, []string{"PUBLISHERS=cache,static"})
	}
	if envValue(out, "SITE_RENDER_MODE") == "" {
		out = mergeEnv(out, []string{"SITE_RENDER_MODE=live"})
	}
	if envValue(out, "STATIC_BUILD_CMD") == "" {
		out = mergeEnv(out, []string{"STATIC_BUILD_CMD=/usr/local/bin/sill-one-static-build"})
	}
	if envValue(out, "STATIC_BUILD_TIMEOUT") == "" {
		out = mergeEnv(out, []string{"STATIC_BUILD_TIMEOUT=10m"})
	}
	if envValue(out, "SESSION_ENCRYPTION_KEY") == "" {
		key, err := sessionEncryptionKey(dataDir)
		if err != nil {
			return nil, err
		}
		out = mergeEnv(out, []string{"SESSION_ENCRYPTION_KEY=" + key})
	}
	return out, nil
}

// secretFileNames are the settings a file in /data/secrets may supply. The
// list is fixed so a volume file cannot replace process settings such as PATH.
var secretFileNames = []string{
	"ANALYTICS_API_KEY",
	"CDN_PURGE_ALL_URL",
	"CDN_PURGE_AUTH",
	"CDN_PURGE_URL",
	"CLOUDFLARE_API_TOKEN",
	"CMS_SIGNING_KEY",
	"DEPLOY_HOOK_SECRET",
	"DEPLOY_HOOK_URL",
	"DEPLOY_HOOKS",
	"GITHUB_CLIENT_SECRET",
	"MAILGUN_WEBHOOK_SIGNING_KEY",
	"MEDIA_S3_ACCESS_KEY_ID",
	"MEDIA_S3_SECRET_ACCESS_KEY",
	"OIDC_CLIENT_SECRET",
	"PAGE_CACHE_REDIS_URL",
	"RESEND_WEBHOOK_SECRET",
	"SESSION_ENCRYPTION_KEY",
	"SMTP_PASSWORD",
	"TOTP_ENCRYPTION_KEY",
}

func secretFiles(environ []string, dataDir string, stderr io.Writer) ([]string, error) {
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		return nil, fmt.Errorf("create secrets directory: %w", err)
	}
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		return nil, fmt.Errorf("secure secrets directory: %w", err)
	}
	names := append([]string{}, secretFileNames...)
	entries, err := os.ReadDir(secretsDir)
	if err != nil {
		return nil, fmt.Errorf("read secrets directory: %w", err)
	}
	known := make(map[string]bool, len(names))
	for _, name := range names {
		known[name] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if oidcSecretFileName(name) && !known[name] {
			names = append(names, name)
			known[name] = true
		}
	}
	out := environ
	for _, name := range names {
		file := filepath.Join(secretsDir, name)
		raw, err := os.ReadFile(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s secret file: %w", name, err)
		}
		if err := os.Chmod(file, 0o600); err != nil {
			return nil, fmt.Errorf("secure %s secret file: %w", name, err)
		}
		value := strings.TrimRight(string(raw), "\r\n")
		if environmentValue := envValue(out, name); environmentValue != "" {
			if name == "SESSION_ENCRYPTION_KEY" && value != "" && value != environmentValue {
				_, _ = fmt.Fprintln(stderr, "sill-one: SESSION_ENCRYPTION_KEY from the environment overrides a different key in the secrets file")
			}
			continue
		}
		if value != "" {
			out = mergeEnv(out, []string{name + "=" + value})
		}
	}
	return out, nil
}

func oidcSecretFileName(name string) bool {
	if !strings.HasPrefix(name, "OIDC_") || !strings.HasSuffix(name, "_CLIENT_SECRET") {
		return false
	}
	key := strings.TrimSuffix(strings.TrimPrefix(name, "OIDC_"), "_CLIENT_SECRET")
	if key == "" {
		return false
	}
	for _, r := range key {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func envValue(environ []string, key string) string {
	for i := len(environ) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(environ[i], "=")
		if ok && name == key {
			return value
		}
	}
	return ""
}

func sessionEncryptionKey(dataDir string) (string, error) {
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		return "", fmt.Errorf("create secrets directory: %w", err)
	}
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		return "", fmt.Errorf("secure secrets directory: %w", err)
	}
	keyPath := filepath.Join(secretsDir, "SESSION_ENCRYPTION_KEY")
	if raw, err := os.ReadFile(keyPath); err == nil {
		if key := strings.TrimSpace(string(raw)); key != "" {
			if err := os.Chmod(keyPath, 0o600); err != nil {
				return "", fmt.Errorf("secure session encryption key: %w", err)
			}
			return key, nil
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read session encryption key: %w", err)
	}
	// PG_VERSION means a database from an earlier start, whose sealed values only
	// the old key opens.
	if _, err := os.Stat(filepath.Join(dataDir, "postgres", "PG_VERSION")); err == nil {
		return "", fmt.Errorf("%s is missing or empty but the database already exists: put the old key back in that file, or set SESSION_ENCRYPTION_KEY to it", keyPath)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read PostgreSQL data directory: %w", err)
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate session encryption key: %w", err)
	}
	key := hex.EncodeToString(random)
	if err := writeKeyFile(keyPath, key); err != nil {
		return "", fmt.Errorf("write session encryption key: %w", err)
	}
	return key, nil
}

// writeKeyFile puts the whole key at path or nothing, so a stop halfway never
// leaves a short key behind.
func writeKeyFile(path, key string) error {
	// CreateTemp makes the file at mode 0600.
	temp, err := os.CreateTemp(filepath.Dir(path), ".session-key-*")
	if err != nil {
		return err
	}
	// After the rename there is nothing left to remove.
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.WriteString(key)
	if err == nil {
		err = temp.Sync()
	}
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func withLoopbackTrustedProxy(value string) string {
	const loopback = "127.0.0.1/32"
	if value == "" {
		return loopback
	}
	for _, proxy := range strings.Split(value, ",") {
		if strings.TrimSpace(proxy) == loopback {
			return value
		}
	}
	return value + "," + loopback
}
