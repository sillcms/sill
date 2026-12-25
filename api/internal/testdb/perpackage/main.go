// Command perpackage gives each package's tests their own database, so that
// scripts/go-test.sh can test several packages at once.
//
//	go test -exec 'perpackage DIR' ./...   runs one test binary
//	perpackage -clean                      drops the databases such runs made
//	perpackage -may-create                 prints yes if the user may create databases
//
// All read TEST_DATABASE_URL. The first two need a user who may create databases.
package main

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"
)

const marker = "_p_"

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "perpackage:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return errors.New("parse TEST_DATABASE_URL")
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("connect to the test database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	if len(args) == 1 && args[0] == "-clean" {
		return clean(ctx, conn, config.Database)
	}
	if len(args) == 1 && args[0] == "-may-create" {
		return mayCreate(ctx, conn)
	}
	if len(args) < 2 {
		return errors.New("usage: perpackage -clean | -may-create | DIR BINARY [ARG...]")
	}

	// go test runs a test binary in its package's directory.
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	name := databaseName(config.Database, dir)
	// An interrupted run can have left it with rows or an old schema.
	if err := drop(ctx, conn, name); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+pgx.Identifier{name}.Sanitize()); err != nil {
		return fmt.Errorf("create database %s: %w", name, err)
	}
	// Files a test leaves in the temporary directory, or looks for there, stay
	// within its package.
	temp, err := os.MkdirTemp(args[0], "")
	if err != nil {
		return err
	}
	if err := countRunning(args[0]); err != nil {
		return err
	}
	own, err := withDatabase(databaseURL, name)
	if err != nil {
		return err
	}
	if err := errors.Join(os.Setenv("TEST_DATABASE_URL", own), os.Setenv("TMPDIR", temp), conn.Close(ctx)); err != nil {
		return err
	}
	// Replacing this process leaves go test's signals and the exit status to the tests.
	return syscall.Exec(args[1], args[1:], os.Environ())
}

var unsafeName = regexp.MustCompile(`[^a-z0-9]+`)

// databaseName is the database of the package in dir. It fits PostgreSQL's 63
// bytes, and packages with the same last path element get different ones.
func databaseName(base, dir string) string {
	last := unsafeName.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "_")
	suffix := fmt.Sprintf("_%08x", crc32.ChecksumIEEE([]byte(dir)))
	name := prefix(base) + last
	return name[:min(len(name), 63-len(suffix))] + suffix
}

// prefix starts the name of every database made beside base, short enough to
// survive databaseName cutting the name to length. The checksum keeps apart
// bases that are alike as far as they are kept, so that -clean drops only its own.
func prefix(base string) string {
	kept := strings.ToValidUTF8(base[:min(len(base), 30)], "") // the cut can split a character
	return fmt.Sprintf("%s%s%08x_", kept, marker, crc32.ChecksumIEEE([]byte(base)))
}

// mayCreateSQL asks what PostgreSQL asks before CREATE DATABASE.
const mayCreateSQL = `SELECT rolsuper OR rolcreatedb FROM pg_roles WHERE rolname = current_user`

func mayCreate(ctx context.Context, conn *pgx.Conn) error {
	var may bool
	if err := conn.QueryRow(ctx, mayCreateSQL).Scan(&may); err != nil {
		return fmt.Errorf("read the rights of the database user: %w", err)
	}
	answer := "no"
	if may {
		answer = "yes"
	}
	_, err := fmt.Println(answer)
	return err
}

// countRunning records in dir how many test binaries are running, this one
// included. Exec keeps the process id, so a pid- file names its binary.
func countRunning(dir string) error {
	pid := os.Getpid()
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("pid-%d", pid)), nil, 0o600); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(dir, "pid-*"))
	if err != nil {
		return err
	}
	running := 0
	for _, file := range files {
		other, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(file), "pid-"))
		if err == nil && syscall.Kill(other, 0) == nil {
			running++
		}
	}
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("running-%d-%d", running, pid)), nil, 0o600)
}

// isURL tells a URL from keywords by the two prefixes that pgx looks for.
func isURL(databaseURL string) bool {
	return strings.HasPrefix(databaseURL, "postgres://") || strings.HasPrefix(databaseURL, "postgresql://")
}

// withDatabase is databaseURL with name as its database.
func withDatabase(databaseURL, name string) (string, error) {
	if !isURL(databaseURL) {
		return databaseURL + " dbname='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(name) + "'", nil
	}
	u, err := url.Parse(databaseURL)
	if err != nil {
		return "", errors.New("parse TEST_DATABASE_URL")
	}
	u.Path, u.RawPath = "/"+name, ""
	q := u.Query()
	q.Del("dbname")
	q.Del("database")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func drop(ctx context.Context, conn *pgx.Conn, name string) error {
	if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()+` WITH (FORCE)`); err != nil {
		return fmt.Errorf("drop database %s: %w", name, err)
	}
	return nil
}

func clean(ctx context.Context, conn *pgx.Conn, base string) error {
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE starts_with(datname, $1) AND datname <> current_database()`, prefix(base))
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := drop(ctx, conn, name); err != nil {
			return err
		}
	}
	return nil
}
