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

func TestPreparePostgreSQLInitializesInASiblingAndRenamesIt(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	dirPath := filepath.Join(root, "initdb-dir")
	initdb := "#!/bin/sh\n" +
		"while [ \"$#\" -gt 0 ]; do\n" +
		"  if [ \"$1\" = \"-D\" ]; then\n" +
		"    shift\n" +
		"    if [ -n \"$(ls -A \"$1\" 2>/dev/null)\" ]; then echo 'initdb: directory is not empty' >&2; exit 1; fi\n" +
		"    printf '%s\\n' \"$1\" > '" + dirPath + "'\n" +
		"    echo 17 > \"$1/PG_VERSION\"\n" +
		"  fi\n" +
		"  shift\n" +
		"done\n"
	if err := os.WriteFile(filepath.Join(binDir, "initdb"), []byte(initdb), 0o755); err != nil {
		t.Fatalf("write fake initdb: %v", err)
	}
	layout := PostgreSQLLayout{
		DataDir:   filepath.Join(root, "data", "postgres"),
		SocketDir: filepath.Join(root, "data", "postgres-run"),
		BinDir:    binDir,
	}
	leftover := layout.DataDir + ".init"
	if err := os.MkdirAll(leftover, 0o700); err != nil {
		t.Fatalf("mkdir leftover initialization directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "partial"), []byte("interrupted"), 0o600); err != nil {
		t.Fatalf("write leftover initialization file: %v", err)
	}

	initialized, err := PreparePostgreSQL(context.Background(), layout, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("PreparePostgreSQL: %v", err)
	}
	if !initialized {
		t.Fatal("PreparePostgreSQL did not report first initialization")
	}
	initDir := strings.TrimSpace(readFile(t, dirPath))
	if initDir == layout.DataDir {
		t.Fatalf("initialization directory = %q, want a sibling renamed into place after success", initDir)
	}
	if filepath.Dir(initDir) != filepath.Dir(layout.DataDir) {
		t.Fatalf("initialization directory = %q, want a sibling of %q on the same volume", initDir, layout.DataDir)
	}
	if got := strings.TrimSpace(readFile(t, filepath.Join(layout.DataDir, "PG_VERSION"))); got != "17" {
		t.Fatalf("final PG_VERSION = %q, want the initialized cluster renamed into place", got)
	}
	if _, err := os.Stat(initDir); !os.IsNotExist(err) {
		t.Fatalf("temporary initialization directory still exists after rename: %v", err)
	}
}

func TestPreparePostgreSQLLeavesAFinishedDatabaseUntouched(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	calledPath := filepath.Join(root, "initdb-called")
	initdb := "#!/bin/sh\ntouch '" + calledPath + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "initdb"), []byte(initdb), 0o755); err != nil {
		t.Fatalf("write fake initdb: %v", err)
	}
	layout := PostgreSQLLayout{
		DataDir:   filepath.Join(root, "data", "postgres"),
		SocketDir: filepath.Join(root, "data", "postgres-run"),
		BinDir:    binDir,
	}
	if err := os.MkdirAll(layout.DataDir, 0o700); err != nil {
		t.Fatalf("mkdir postgres data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(layout.DataDir, "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
		t.Fatalf("write PG_VERSION: %v", err)
	}
	if err := os.WriteFile(filepath.Join(layout.DataDir, "sentinel"), []byte("database bytes"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	initialized, err := PreparePostgreSQL(context.Background(), layout, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("PreparePostgreSQL: %v", err)
	}
	if initialized {
		t.Fatal("PreparePostgreSQL reported initialization for a finished database")
	}
	if got := readFile(t, filepath.Join(layout.DataDir, "sentinel")); got != "database bytes" {
		t.Fatalf("sentinel = %q, want the finished database untouched", got)
	}
	if _, err := os.Stat(calledPath); !os.IsNotExist(err) {
		t.Fatal("initdb ran against a finished database")
	}
}
