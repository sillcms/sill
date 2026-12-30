package oneadmin

import (
	"testing"
	"time"
)

// SetMediaAnswerTimeout shortens the wait for the site's front door for one test.
func SetMediaAnswerTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	before := mediaAnswerTimeout
	mediaAnswerTimeout = d
	t.Cleanup(func() { mediaAnswerTimeout = before })
}
