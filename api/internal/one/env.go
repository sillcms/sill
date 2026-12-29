package one

import (
	"errors"
	"strings"
)

// PrepareEnvironment validates operator settings and returns the environment
// the container's programs run with.
func PrepareEnvironment(environ []string, dataDir string) ([]string, error) {
	if envValue(environ, "SITE_URL") == "" || envValue(environ, "ADMIN_URL") == "" {
		return nil, errors.New("SITE_URL and ADMIN_URL are required, for example SITE_URL=https://www.example.com ADMIN_URL=https://admin.example.com")
	}
	return environ, nil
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
