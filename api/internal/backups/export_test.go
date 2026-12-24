package backups

import (
	"testing"
	"time"
)

var (
	Fence         = (*Store).fence
	HoldPgRestore = holdPgRestore
)

// HeartbeatEvery shortens the time between the heartbeats of the servers that a
// test starts.
func HeartbeatEvery(t *testing.T, interval time.Duration) {
	usual := defaultHeartbeat.interval
	t.Cleanup(func() { defaultHeartbeat.interval = usual })
	defaultHeartbeat.interval = interval
}
