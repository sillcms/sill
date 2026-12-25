// Command perpackage gives each package's tests their own database, so that
// scripts/go-test.sh can test several packages at once.
//
//	go test -exec 'perpackage DIR' ./...   runs one test binary
//	perpackage -clean                      drops the databases such runs made
//
// Both read TEST_DATABASE_URL, whose user must be able to create databases.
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
	if len(args) < 2 {
		return errors.New("usage: perpackage -clean | perpackage DIR BINARY [ARG...]")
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
// survive databaseName cutting the name to length.
func prefix(base string) string {
	return base[:min(len(base), 40)] + marker
}

// withDatabase is databaseURL with name as its database.
func withDatabase(databaseURL, name string) (string, error) {
	// The two prefixes by which pgx knows a URL from keywords.
	if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
		return databaseURL + " dbname=" + name, nil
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
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE starts_with(datname, $1)`, prefix(base))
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
