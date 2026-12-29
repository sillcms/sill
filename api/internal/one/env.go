package one

import (
	"errors"
	"path/filepath"
	"strings"
)

// PrepareEnvironment validates operator settings and returns the environment
// the container's programs run with.
func PrepareEnvironment(environ []string, dataDir string) ([]string, error) {
	if envValue(environ, "SITE_URL") == "" || envValue(environ, "ADMIN_URL") == "" {
		return nil, errors.New("SITE_URL and ADMIN_URL are required, for example SITE_URL=https://www.example.com ADMIN_URL=https://admin.example.com")
	}
	out := mergeEnv(environ, []string{
		"DATABASE_URL=postgres://cms@/cms?host=" + filepath.Join(dataDir, "postgres-run") + "&sslmode=disable",
		"LISTEN_ADDR=127.0.0.1:8795",
		"SITE_LISTEN_ADDR=:8080",
		"RENDER_ORIGIN_URL=http://127.0.0.1:4321",
		"CMS_API_URL=http://127.0.0.1:8795",
		"CMS_MEDIA_URL=http://127.0.0.1:8080",
		"TRUSTED_PROXIES=127.0.0.1/32",
		"MEDIA_DIR=" + filepath.Join(dataDir, "media"),
		"STATIC_OUTPUT_DIR=" + filepath.Join(dataDir, "site"),
		"BACKUP_DIR=" + filepath.Join(dataDir, "backups"),
		"EXPORT_DIR=" + filepath.Join(dataDir, "exports"),
		"WEB_DIR=/opt/sill/web",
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
		out = mergeEnv(out, []string{"STATIC_BUILD_CMD=bun run build"})
	}
	if envValue(out, "STATIC_BUILD_TIMEOUT") == "" {
		out = mergeEnv(out, []string{"STATIC_BUILD_TIMEOUT=10m"})
	}
	return out, nil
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
