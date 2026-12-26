package sitecache

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

// shortenReadTimeout shortens the front door's read limit for a test.
func shortenReadTimeout(t *testing.T, limit time.Duration) {
	t.Helper()
	if readTimeout <= 0 {
		t.Fatalf("readTimeout = %s, want above 0", readTimeout)
	}
	usual := readTimeout
	t.Cleanup(func() { readTimeout = usual })
	readTimeout = limit
}

func TestShortenReadTimeoutRequiresAProductionLimit(t *testing.T) {
	if os.Getenv("TEST_ZERO_FRONT_DOOR_READ_TIMEOUT") == "1" {
		readTimeout = 0
		shortenReadTimeout(t, time.Second)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestShortenReadTimeoutRequiresAProductionLimit$")
	cmd.Env = append(os.Environ(), "TEST_ZERO_FRONT_DOOR_READ_TIMEOUT=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Error("the helper accepted a production limit of 0")
	} else if !bytes.Contains(out, []byte("want above 0")) {
		t.Errorf("the helper failed for another reason: %v\n%s", err, out)
	}
}
