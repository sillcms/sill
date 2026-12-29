package one

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckPostgreSQLVersionRefusesAnotherMajor(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("16\n"), 0o600); err != nil {
		t.Fatalf("write PG_VERSION: %v", err)
	}

	err := CheckPostgreSQLVersion(dir, "17")
	if err == nil {
		t.Fatal("CheckPostgreSQLVersion accepted a PostgreSQL 16 data directory")
	}
	if !strings.Contains(err.Error(), "backup") || !strings.Contains(err.Error(), "16") || !strings.Contains(err.Error(), "17") {
		t.Fatalf("error = %q, want it to name both versions and the backup path", err)
	}
}

func TestPreparePostgreSQLFirstStartUsesSocketOnlyInitdb(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	argsPath := filepath.Join(root, "initdb-args")
	initdb := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + argsPath + "'\n" +
		"while [ \"$#\" -gt 0 ]; do if [ \"$1\" = \"-D\" ]; then shift; echo 17 > \"$1/PG_VERSION\"; fi; shift; done\n"
	if err := os.WriteFile(filepath.Join(binDir, "initdb"), []byte(initdb), 0o755); err != nil {
		t.Fatalf("write fake initdb: %v", err)
	}
	layout := PostgreSQLLayout{
		DataDir:   filepath.Join(root, "postgres"),
		SocketDir: filepath.Join(root, "postgres-run"),
		BinDir:    binDir,
	}
	initialized, err := PreparePostgreSQL(context.Background(), layout, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("PreparePostgreSQL: %v", err)
	}
	if !initialized {
		t.Fatal("PreparePostgreSQL did not report first initialization")
	}
	args := readFile(t, argsPath)
	for _, want := range []string{"--auth-local=trust", "--auth-host=scram-sha-256", "--username=cms"} {
		if !strings.Contains(args, want) {
			t.Errorf("initdb args =\n%s\nwant %q", args, want)
		}
	}
	for _, dir := range []string{layout.DataDir, layout.SocketDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("%s mode = %o, want 700", dir, got)
		}
	}
}
