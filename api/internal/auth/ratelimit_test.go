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

func TestRateLimiterFullOfExpiredKeysMakesRoomForNewOnes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewRateLimiter(1, 15*time.Minute)
	l.Now = func() time.Time { return now }
	l.maxKeys = 50
	l.Decide("first") // sweeps, so the next regular sweep is 15 minutes away
	now = now.Add(time.Minute)
	for i := range 60 {
		l.Decide("flood" + strconv.Itoa(i))
	}
	now = now.Add(14*time.Minute + time.Second)
	l.Decide("sweep") // the regular sweep: the flood has not expired yet
	now = now.Add(time.Minute)
	if d := l.Decide("visitor"); !d.Allowed || len(l.buckets) > 3 {
		t.Fatalf("a minute after the flood expired: allowed %v with %d buckets held, want the expired ones swept", d.Allowed, len(l.buckets))
	}
}

func TestRateLimiterFullOfLiveKeysSweepsAtMostEveryTenSeconds(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewRateLimiter(1, 15*time.Minute)
	l.Now = func() time.Time { return now }
	l.maxKeys = 5
	sweeps, last := 0, l.lastSweep
	for i := range 300 {
		now = now.Add(100 * time.Millisecond)
		l.Decide("flood" + strconv.Itoa(i))
		if !l.lastSweep.Equal(last) {
			sweeps, last = sweeps+1, l.lastSweep
		}
	}
	if sweeps > 4 {
		t.Fatalf("%d sweeps in 30 seconds of flood, want at most 4", sweeps)
	}
}
