package auth

import (
	"strconv"
	"testing"
	"time"
)

// A full map is the flood case: every key is live, so nothing can be swept.
func fullLimiter(b *testing.B) *RateLimiter {
	b.Helper()
	l := NewRateLimiter(10, time.Minute)
	now := time.Unix(1_800_000_000, 0)
	l.Now = func() time.Time { return now }
	for i := range 100_001 {
		l.Decide("k" + strconv.Itoa(i))
	}
	return l
}

func BenchmarkDecideFullMapExistingKey(b *testing.B) {
	l := fullLimiter(b)
	b.ResetTimer()
	for b.Loop() {
		l.Decide("k5")
	}
}

func BenchmarkDecideFullMapNewKey(b *testing.B) {
	l := fullLimiter(b)
	keys := make([]string, 1024)
	for i := range keys {
		keys[i] = "new" + strconv.Itoa(i)
	}
	b.ResetTimer()
	i := 0
	for b.Loop() {
		l.Decide(keys[i%len(keys)])
		i++
	}
}
