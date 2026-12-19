package auth

import (
	"strconv"
	"testing"
	"time"
)

func TestRateLimiterNeverHoldsMoreThanTheCap(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewRateLimiter(2, time.Minute)
	l.Now = func() time.Time { return now }
	l.maxKeys = 50
	for i := range 1000 {
		l.Decide("flood" + strconv.Itoa(i))
		if len(l.buckets) > l.maxKeys {
			t.Fatalf("after %d keys the limiter holds %d, want at most %d", i+1, len(l.buckets), l.maxKeys)
		}
	}
	// Keys past the cap share one overflow budget; keys already counted keep theirs.
	if !l.Decide("flood0").Allowed {
		t.Fatal("a key inside the cap was refused because the overflow bucket ran out")
	}
	if l.Decide("another-new-key").Allowed {
		t.Fatal("a new key past the cap was allowed after the shared overflow budget of 2 ran out")
	}
	// Once the window passes, the sweep frees the map for new keys again.
	now = now.Add(time.Minute + time.Second)
	if d := l.Decide("fresh"); !d.Allowed || len(l.buckets) > 1 {
		t.Fatalf("after the window: allowed %v, %d buckets, want allowed and the map swept", d.Allowed, len(l.buckets))
	}
}

func TestRateLimiterSweepsAtMostOncePerWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewRateLimiter(1, time.Minute)
	l.Now = func() time.Time { return now }
	l.Decide("a")
	swept := l.lastSweep
	now = now.Add(10 * time.Second)
	l.Decide("b")
	if !l.lastSweep.Equal(swept) {
		t.Fatal("limiter swept again within the same window")
	}
}
