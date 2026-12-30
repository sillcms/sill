// Package one supervises the programs in the single-container image.
package one

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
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

// PostgreSQLLayout locates the database files and server programs in the image.
type PostgreSQLLayout struct {
	DataDir   string
	SocketDir string
	BinDir    string
}

// PostgreSQLMajor is the server major version the image carries.
const PostgreSQLMajor = "17"

// PreparePostgreSQL creates a first data directory with passwordless access
// only on the local socket. Host authentication needs a password, and the
// server starts with no network listener, so no network port accepts one.
func PreparePostgreSQL(ctx context.Context, layout PostgreSQLLayout, stdout, stderr io.Writer) (bool, error) {
	if err := CheckPostgreSQLVersion(layout.DataDir, PostgreSQLMajor); err != nil {
		return false, err
	}
	if err := secureDir(layout.SocketDir); err != nil {
		return false, fmt.Errorf("PostgreSQL socket directory: %w", err)
	}
	if _, err := os.Stat(filepath.Join(layout.DataDir, "PG_VERSION")); err == nil {
		return false, secureDir(layout.DataDir)
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("read PostgreSQL data directory: %w", err)
	}
	if err := clearEmptyDataDir(layout.DataDir); err != nil {
		return false, err
	}
	initDir := layout.DataDir + ".init"
	if err := os.RemoveAll(initDir); err != nil {
		return false, fmt.Errorf("remove interrupted PostgreSQL initialization: %w", err)
	}
	if err := secureDir(initDir); err != nil {
		return false, fmt.Errorf("PostgreSQL initialization directory: %w", err)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(layout.BinDir, "initdb"),
		"-D", initDir,
		"--username=cms",
		"--auth-local=trust",
		"--auth-host=scram-sha-256",
	)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(initDir)
		return false, fmt.Errorf("initialize PostgreSQL: %w", err)
	}
	if _, err := os.Stat(filepath.Join(initDir, "PG_VERSION")); err != nil {
		_ = os.RemoveAll(initDir)
		return false, fmt.Errorf("initialized PostgreSQL cluster has no PG_VERSION: %w", err)
	}
	if err := os.Rename(initDir, layout.DataDir); err != nil {
		return false, fmt.Errorf("move initialized PostgreSQL cluster into place: %w", err)
	}
	if err := secureDir(layout.DataDir); err != nil {
		return false, fmt.Errorf("PostgreSQL data directory: %w", err)
	}
	return true, nil
}

func clearEmptyDataDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read PostgreSQL data directory: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("PostgreSQL data directory %s is not empty but has no PG_VERSION; refusing to remove it", dir)
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("remove empty PostgreSQL data directory: %w", err)
	}
	return nil
}

func secureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}
