package backups

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestRestoreScriptsLeaveTableRowsOutOfTheirErrors(t *testing.T) {
	_, pool, _ := newTestStore(t)
	const secret = "value-of-a-private-row"

	for _, tc := range []struct{ name, tables, says string }{
		{"while the rows are loaded", `
			CREATE FUNCTION in_source() RETURNS boolean LANGUAGE sql AS $$SELECT coalesce(current_setting('test.in_source', true), '') = 'on'$$;
			SET test.in_source = 'on';
			CREATE TABLE notes (body text, CONSTRAINT notes_source CHECK (in_source()));
			INSERT INTO notes VALUES ('` + secret + `');`, "notes_source"},
		{"in the last steps", `
			CREATE TABLE backups (file_key text, status text, error text, finished_at timestamptz, CONSTRAINT backups_no_error CHECK (error = ''));
			INSERT INTO backups VALUES ('` + secret + `', 'running', '');`, "backups_no_error"},
	} {
		source := scratchTarget(t, pool)
		conn, err := pgx.Connect(t.Context(), source)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(t.Context(), tc.tables); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		script := func(name string, env []string, args ...string) (string, error) {
			cmd := exec.CommandContext(t.Context(), "bash", append([]string{"../../../scripts/" + name}, args...)...)
			cmd.Env = append(os.Environ(), env...)
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		dir := t.TempDir()
		if out, err := script("backup.sh", []string{"DATABASE_URL=" + source}, dir); err != nil {
			t.Fatalf("scripts/backup.sh: %v\n%s", err, out)
		}
		dumps, err := filepath.Glob(filepath.Join(dir, "*.dump"))
		if err != nil || len(dumps) != 1 {
			t.Fatalf("dumps = %v, %v", dumps, err)
		}

		check := func(t *testing.T, out string, err error) {
			t.Helper()
			if err == nil {
				t.Fatalf("the restore succeeded:\n%s", out)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the output does not name %s:\n%s", tc.says, out)
			}
			if strings.Contains(out, secret) {
				t.Errorf("the output quotes a row:\n%s", out)
			}
		}
		t.Run("restore.sh "+tc.name, func(t *testing.T) {
			out, err := script("restore.sh", []string{"RESTORE_DATABASE_URL=" + scratchTarget(t, pool), "DATABASE_URL="}, "--exact", dumps[0])
			check(t, out, err)
		})
		t.Run("restore-drill.sh "+tc.name, func(t *testing.T) {
			out, err := script("restore-drill.sh", []string{"TEST_DATABASE_URL=" + source})
			check(t, out, err)
		})
	}
}
