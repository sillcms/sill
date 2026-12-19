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
	// Keys already counted keep their own budget while the map is full.
	if !l.Decide("flood0").Allowed {
		t.Fatal("a key inside the cap was refused once the limiter was full")
	}
	if len(l.overflow) != rateLimiterOverflowBuckets {
		t.Fatalf("overflow buckets = %d, want %d", len(l.overflow), rateLimiterOverflowBuckets)
	}
	// Once the window passes, the sweep frees the map for new keys again.
	now = now.Add(time.Minute + time.Second)
	if d := l.Decide("fresh"); !d.Allowed || len(l.buckets) > 1 {
		t.Fatalf("after the window: allowed %v, %d buckets, want allowed and the map swept", d.Allowed, len(l.buckets))
	}
}

func TestRateLimiterOverflowKeysDoNotShareOneBucket(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewRateLimiter(2, time.Minute)
	l.Now = func() time.Time { return now }
	l.maxKeys = 1
	l.Decide("inside")

	// Exhaust the overflow bucket of one new key.
	for range 2 {
		l.Decide("flooder")
	}
	if l.Decide("flooder").Allowed {
		t.Fatal("a new key past the cap was allowed after its overflow budget of 2 ran out")
	}
	// Another new key in a different overflow bucket still has its budget.
	flooded := l.overflowIndex("flooder")
	for i := range 10_000 {
		key := "visitor" + strconv.Itoa(i)
		if l.overflowIndex(key) == flooded {
			continue
		}
		if d := l.Decide(key); !d.Allowed || d.Remaining != 1 {
			t.Fatalf("new key %q in another overflow bucket: allowed %v remaining %d, want allowed with 1 left", key, d.Allowed, d.Remaining)
		}
		return
	}
	t.Fatal("no key hashed to a different overflow bucket")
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
