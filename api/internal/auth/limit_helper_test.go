package auth

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestLeaveLockTimeoutRequiresAProductionLimit(t *testing.T) {
	if os.Getenv("TEST_ZERO_LEAVE_LOCK") == "1" {
		leaveLockTimeout = 0
		LeaveLockTimeout(t, time.Second)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestLeaveLockTimeoutRequiresAProductionLimit$")
	cmd.Env = append(os.Environ(), "TEST_ZERO_LEAVE_LOCK=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Error("the helper accepted a production limit of 0")
	} else if !bytes.Contains(out, []byte("want above 0")) {
		t.Errorf("the helper failed for another reason: %v\n%s", err, out)
	}
}
