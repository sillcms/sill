package testdb

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestMissingURLFails(t *testing.T) {
	if !missingURLFails("true") {
		t.Error("CI=true with no TEST_DATABASE_URL must fail, not skip")
	}
	if missingURLFails("") {
		t.Error("without CI a missing TEST_DATABASE_URL must still skip")
	}
}

// TestOpenChild is the body the tests below run in a child process; on its own
// it does nothing.
func TestOpenChild(t *testing.T) {
	if os.Getenv("TESTDB_OPEN_CHILD") == "" {
		t.Skip("runs only as a child of TestOpenWithoutDatabase")
	}
	Open(t)
}

// runOpenChild runs TestOpenChild in this test binary with no
// TEST_DATABASE_URL and the given extra environment.
func runOpenChild(t *testing.T, extra ...string) (string, error) {
	t.Helper()
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "CI=") || strings.HasPrefix(kv, "TEST_DATABASE_URL=")
	})
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOpenChild$", "-test.v")
	cmd.Env = append(env, append([]string{"TESTDB_OPEN_CHILD=1"}, extra...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestOpenWithoutDatabase calls Open itself, so restoring an unconditional
// skip in it fails here.
func TestOpenWithoutDatabase(t *testing.T) {
	out, err := runOpenChild(t, "CI=true")
	if err == nil || !strings.Contains(out, "--- FAIL: TestOpenChild") {
		t.Errorf("Open with CI set and no TEST_DATABASE_URL must fail; err = %v, output:\n%s", err, out)
	}

	out, err = runOpenChild(t)
	if err != nil || !strings.Contains(out, "--- SKIP: TestOpenChild") || !strings.Contains(out, "TEST_DATABASE_URL is not set") {
		t.Errorf("Open without CI and without TEST_DATABASE_URL must skip; err = %v, output:\n%s", err, out)
	}
}
