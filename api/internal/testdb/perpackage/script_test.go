package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// scriptRun runs scripts/go-test.sh with the real build of perpackage and a
// shell function body in place of go test.
type scriptRun struct {
	cmd              *exec.Cmd
	dir, temp        string
	output, testArgs string
}

func newScriptRun(t *testing.T, databaseURL, goTest string) *scriptRun {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	r := &scriptRun{dir: t.TempDir(), temp: filepath.Join(t.TempDir(), "with space")}
	if err := os.Mkdir(r.temp, 0o700); err != nil {
		t.Fatal(err)
	}
	r.output, r.testArgs = filepath.Join(r.dir, "output"), filepath.Join(r.dir, "go-test-args")
	r.tool(t, "go", fmt.Sprintf("if [ \"$1\" != test ]; then exec '%s' \"$@\"; fi\necho \"$@\" >'%s'\n%s\n", realGo, r.testArgs, goTest))
	out, err := os.Create(r.output)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = out.Close() })
	r.cmd = exec.CommandContext(t.Context(), "bash", "../../../../scripts/go-test.sh")
	// A file, not a pipe: Wait must return when the script does, not when
	// everything it started has.
	r.cmd.Stdout, r.cmd.Stderr = out, out
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	r.cmd.Env = append(os.Environ(), "PATH="+r.dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TMPDIR="+r.temp, "TEST_DATABASE_URL="+databaseURL, "TEST_PACKAGES=2", "CI=")
	return r
}

func (r *scriptRun) tool(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set but CI is set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	return databaseURL
}

func connect(t *testing.T, databaseURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal("connect to the test database")
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// needsCreateDatabase skips a test of grouped runs for a user who gets none.
func needsCreateDatabase(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	var may bool
	if err := conn.QueryRow(t.Context(), mayCreateSQL).Scan(&may); err != nil {
		t.Fatal(err)
	}
	if !may {
		t.Skip("the test database user may not create databases")
	}
}

func databasesBeside(t *testing.T, conn *pgx.Conn) (n int) {
	t.Helper()
	if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_database WHERE starts_with(datname, $1)`,
		prefix(conn.Config().Database)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Two test binaries, each started through -exec ($6) from a directory of its
// own, and a file of a test that has the name of a count.
const twoPackages = `for dir in . ..; do (cd $dir && eval "$6 $(command -v sleep) 3") & done
wait
eval "set -- $6"
mkdir "$2/of-a-test"
touch "$2/of-a-test/running-9-1"`

func TestScriptRunsPackagesAtOnce(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	conn := connect(t, databaseURL)
	needsCreateDatabase(t, conn)
	r := newScriptRun(t, databaseURL, twoPackages)
	err := r.cmd.Run()
	out := read(r.output)
	if err != nil || !strings.Contains(out, "up to 2 packages ran at once") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
	if args := read(r.testArgs); !strings.HasPrefix(args, "test -p 2 ") {
		t.Errorf("go %s, want -p 2", args)
	}
	if n := databasesBeside(t, conn); n != 0 {
		t.Errorf("%d databases left behind", n)
	}
}

func TestScriptTestsOneAtATimeWithoutTheRightToCreateDatabases(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	conn := connect(t, databaseURL)
	role := "perpackage_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := uuid.NewString()
	var may bool
	if err := conn.QueryRow(t.Context(), `SELECT rolsuper OR rolcreaterole FROM pg_roles WHERE rolname = current_user`).Scan(&may); err != nil {
		t.Fatal(err)
	}
	if !may {
		t.Skip("the test database user may not create roles")
	}
	if _, err := conn.Exec(t.Context(), `CREATE ROLE `+role+` LOGIN NOCREATEDB PASSWORD '`+password+`'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(context.Background(), `DROP ROLE `+role); err != nil {
			t.Error(err)
		}
	})
	limited := databaseURL + " user=" + role + " password=" + password
	if isURL(databaseURL) {
		u, err := url.Parse(databaseURL)
		if err != nil {
			t.Fatal("parse TEST_DATABASE_URL")
		}
		u.User = url.UserPassword(role, password)
		q := u.Query()
		q.Del("user")
		q.Del("password")
		u.RawQuery = q.Encode()
		limited = u.String()
	}

	r := newScriptRun(t, limited, "")
	err := r.cmd.Run()
	out := read(r.output)
	if err != nil || !strings.Contains(out, "may not create databases") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
	if args := read(r.testArgs); !strings.HasPrefix(args, "test -p 1 ") {
		t.Errorf("go %s, want -p 1", args)
	}
	if n := databasesBeside(t, conn); n != 0 {
		t.Errorf("%d databases left behind", n)
	}
}

func TestScriptFailsOnAnyOtherDatabaseError(t *testing.T) {
	testDatabaseURL(t)
	r := newScriptRun(t, "postgres://nobody@127.0.0.1:1/none?sslmode=disable", "")
	if err := r.cmd.Run(); err == nil {
		t.Errorf("succeeded without a database:\n%s", read(r.output))
	}
	if args := read(r.testArgs); args != "" {
		t.Errorf("ran go %s", args)
	}
}

func TestScriptReadsTheLoadInAnyLocale(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	needsCreateDatabase(t, connect(t, databaseURL))
	r := newScriptRun(t, databaseURL, "")
	r.tool(t, "getconf", "echo 1\n")
	r.tool(t, "uptime", `if [ "$LC_ALL" = C ]; then echo "up 1 day, load average: 9.00, 9.00, 9.00"
else echo "up 1 day, load average: 9,00, 9,00, 9,00"; fi
`)
	r.cmd.Env = append(r.cmd.Env, "TEST_PACKAGES=", "LC_ALL=de_DE.UTF-8")
	err := r.cmd.Run()
	if args := read(r.testArgs); err != nil || !strings.HasPrefix(args, "test -p 1 ") {
		t.Errorf("go %s on a busy machine, want -p 1; err = %v, output:\n%s", args, err, read(r.output))
	}
}

// A signal to the group is Ctrl-C or a cancelled job; one to the script alone
// must not drop the databases under tests that go on.
func TestScriptCleansUpAfterASignal(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	needsCreateDatabase(t, connect(t, databaseURL))
	for _, c := range []struct {
		name   string
		signal syscall.Signal
		group  bool
	}{
		{"INT to the group", syscall.SIGINT, true},
		{"TERM to the group", syscall.SIGTERM, true},
		{"TERM to the script", syscall.SIGTERM, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn := connect(t, databaseURL)
			r := newScriptRun(t, databaseURL, "")
			started, finished := filepath.Join(r.dir, "started"), filepath.Join(r.dir, "finished")
			r.tool(t, "go", strings.Replace(read(filepath.Join(r.dir, "go")), "#!/bin/sh\n", "", 1)+
				fmt.Sprintf("eval \"$6 $(command -v true)\"\ntouch '%s'\nsleep 3\ntouch '%s'\n", started, finished))
			if err := r.cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(time.Minute); read(r.output) == "" || !exists(started); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("go test did not start:\n%s", read(r.output))
				}
			}
			if n := databasesBeside(t, conn); n != 1 {
				t.Fatalf("%d databases during the run, want 1:\n%s", n, read(r.output))
			}
			pid := r.cmd.Process.Pid
			if c.group {
				pid = -pid
			}
			if err := syscall.Kill(pid, c.signal); err != nil {
				t.Fatal(err)
			}
			if err := r.cmd.Wait(); err == nil {
				t.Error("an interrupted run succeeded")
			}
			if !c.group && !exists(finished) {
				t.Error("cleaned up while go test was still running")
			}
			if n := databasesBeside(t, conn); n != 0 {
				t.Errorf("%d databases left behind", n)
			}
			if left, err := os.ReadDir(r.temp); err != nil || len(left) != 0 {
				t.Errorf("left in the temporary directory: %v %v", left, err)
			}
		})
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
