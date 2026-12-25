package auth

import (
	"testing"
	"time"
)

var LockOAuthFamily = lockOAuthFamily

var RevokeSignIns = (&Store{}).revokeSignIns

var HoldSignIns = holdSignIns

// LeaveLockTimeout shortens how long DeactivateUser and DeleteUser wait for each
// lock.
func LeaveLockTimeout(t *testing.T, limit time.Duration) {
	usual := leaveLockTimeout
	t.Cleanup(func() { leaveLockTimeout = usual })
	leaveLockTimeout = limit
}
