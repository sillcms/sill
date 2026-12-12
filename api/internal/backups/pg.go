package backups

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgEnv passes the connection to pg_dump and pg_restore through libpq's
// environment variables: a URL on the command line would show the password in
// the process list.
func pgEnv(pool *pgxpool.Pool, database string) []string {
	cc := pool.Config().ConnConfig
	env := append(os.Environ(),
		"PGHOST="+cc.Host,
		"PGPORT="+strconv.Itoa(int(cc.Port)),
		"PGUSER="+cc.User,
		"PGPASSWORD="+cc.Password,
		"PGDATABASE="+database,
	)
	if u, err := url.Parse(pool.Config().ConnString()); err == nil {
		q := u.Query()
		for param, name := range tlsEnv {
			if v := q.Get(param); v != "" {
				env = append(env, name+"="+v)
			}
		}
	}
	return env
}

// tlsEnv maps the URL's TLS parameters to libpq's variables, so the tools
// connect the way the server's own pool does.
var tlsEnv = map[string]string{
	"sslmode":     "PGSSLMODE",
	"sslrootcert": "PGSSLROOTCERT",
	"sslcert":     "PGSSLCERT",
	"sslkey":      "PGSSLKEY",
	"sslcrl":      "PGSSLCRL",
}

// toolError keeps pg_dump or pg_restore output out of the message shown to
// admins; the worker logs it.
type toolError struct {
	tool   string
	err    error
	stderr string
}

func (e *toolError) Error() string { return e.tool + ": " + e.err.Error() + ": " + e.stderr }
func (e *toolError) Unwrap() error { return e.err }

func (e *toolError) noSpace() bool {
	return strings.Contains(e.stderr, "No space left on device")
}

func runTool(ctx context.Context, env []string, tool string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		return "", &toolError{tool: tool, err: err, stderr: strings.TrimSpace(msg)}
	}
	return stdout.String(), nil
}

var majorVersion = regexp.MustCompile(`\(PostgreSQL\) (\d+)`)

// ToolsProblem says why this server cannot run backups, or returns "" when
// pg_dump, pg_restore and psql are installed and pg_dump is at least as new as the
// database server, which pg_dump requires.
func ToolsProblem(ctx context.Context, pool *pgxpool.Pool) string {
	for _, tool := range []string{"pg_dump", "pg_restore", "psql"} {
		if _, err := exec.LookPath(tool); err != nil {
			return tool + " is not installed on the API server"
		}
	}
	out, err := runTool(ctx, os.Environ(), "pg_dump", "--version")
	if err != nil {
		return "pg_dump could not be run"
	}
	m := majorVersion.FindStringSubmatch(out)
	if m == nil {
		return "pg_dump reported an unknown version"
	}
	client, _ := strconv.Atoi(m[1]) // the pattern only matches digits
	var serverNum int
	if err := pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&serverNum); err != nil {
		return "could not read the database server version"
	}
	if server := serverNum / 10000; client < server {
		return fmt.Sprintf("pg_dump %d is older than the database server (PostgreSQL %d)", client, server)
	}
	return ""
}

// skippedOnRestore names the objects a restore leaves alone: the backup
// history, the server heartbeats and River's job tables, so the running
// restore job and its record survive it.
func skippedOnRestore(name string) bool {
	name = strings.TrimSuffix(strings.Trim(name, `"`), "()")
	for _, table := range []string{"backups", "restore_drills", "server_heartbeats"} {
		if name == table || strings.HasPrefix(name, table+"_") {
			return true
		}
	}
	return strings.HasPrefix(name, "river_")
}

// restoreList filters a `pg_restore --list` table of contents down to the
// entries a restore over the live database applies. An entry line reads
// "<id>; <oid> <oid> <type words> <schema> <name words> <owner>"; any name
// word naming a skipped object drops it, which covers its table, data,
// sequences, indexes, constraints, functions and types.
func restoreList(toc string) string {
	var b strings.Builder
	for line := range strings.Lines(toc) {
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, ";") {
			b.WriteString(line)
			continue
		}
		_, rest, ok := strings.Cut(line, ";")
		fields := strings.Fields(rest)
		skip := false
		if ok && len(fields) > 3 {
			for _, f := range fields[2 : len(fields)-1] {
				if skippedOnRestore(f) {
					skip = true
					break
				}
			}
		}
		if !skip {
			b.WriteString(line)
		}
	}
	return b.String()
}

// restartTrashClockSQL gives every entry in a restored trash a fresh 30 days.
// pg_restore loads the entries before it creates the trigger that sets
// trashed_at, so without it a restored entry keeps the backup's clock and the
// next trash purge deletes an entry restored to recover it. A backup from
// before trashed_at existed restores unchanged. The dump empties search_path,
// so it is reset first. scripts/restore.sh runs the same statement.
const restartTrashClockSQL = `RESET search_path;
DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid = to_regclass('entries') AND attname = 'trashed_at' AND NOT attisdropped) THEN
		UPDATE entries SET trashed_at = now() WHERE status = 'trash';
	END IF;
END
$$`

// restoreDump restores the dump's entries in listPath and restarts the trash
// clock in one transaction, so a crash, a cancelled job or a running purge
// cannot see the restored rows with the backup's clock. pg_restore writes
// the restore as SQL first, so a dump that cannot be read stops before the
// database is touched; psql then runs it and the reset with a single COMMIT.
func restoreDump(ctx context.Context, env []string, database, listPath, dumpPath string) error {
	sqlPath := dumpPath + ".sql"
	if err := os.WriteFile(sqlPath, nil, 0o600); err != nil {
		return err
	}
	defer func() { _ = os.Remove(sqlPath) }()
	if _, err := runTool(ctx, env, "pg_restore", "--clean", "--if-exists", "--no-owner", "--no-privileges",
		"--use-list="+listPath, "--file="+sqlPath, dumpPath); err != nil {
		return err
	}
	_, err := runTool(ctx, env, "psql", "--no-password", "--no-psqlrc", "--quiet", "--output=/dev/null",
		"--set=ON_ERROR_STOP=1", "--single-transaction", "--dbname="+database,
		"--file="+sqlPath, "--command="+restartTrashClockSQL)
	return err
}
