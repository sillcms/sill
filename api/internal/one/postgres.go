// Package one supervises the programs in the single-container image.
package one

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckPostgreSQLVersion refuses a data directory written by another major
// version. PostgreSQL itself would only fail later, after opening the
// directory, so the image checks before starting it.
func CheckPostgreSQLVersion(dataDir, major string) error {
	raw, err := os.ReadFile(filepath.Join(dataDir, "PG_VERSION"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read PostgreSQL version: %w", err)
	}
	version := strings.TrimSpace(string(raw))
	if version == major {
		return nil
	}
	return fmt.Errorf("PostgreSQL data directory is version %s, but this image runs PostgreSQL %s; do not start it here: make a backup with the old image, replace /data with an empty volume, start this image and restore the backup", version, major)
}
