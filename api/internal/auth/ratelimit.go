package auth

import (
	"hash/maphash"
	"log/slog"
	"sync"
	"time"
)

// RateLimiter allows at most Max attempts per key in each fixed Window. It is
// in memory, so every API process counts on its own.
type RateLimiter struct {
	Max    int
	Window time.Duration
	// Now reads the clock; nil uses time.Now. Tests set it to step through
	// minutes without waiting.
	Now func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	// maxKeys caps live buckets. Client keys come from request addresses, so a
	// flood of fresh ones must not grow the map.
	maxKeys   int
	lastSweep time.Time
	// overflow holds the counts of new keys while buckets is full. Each key
	// hashes to one of rateLimiterOverflowBuckets, so a flood of fresh keys
	// evicts nobody's count and uses up only the overflow buckets it lands in.
	overflow     []bucket
	overflowSeed maphash.Seed
	// fullLogged is when the limiter last logged that it was full.
	fullLogged time.Time
}

// rateLimiterMaxKeys is the live-key cap, the same as the front door's public
// API limiter.
const rateLimiterMaxKeys = 100_000

// rateLimiterFullSweep is the least time between two sweeps of a full limiter.
// A sweep scans every bucket under the lock, so a flood must not start one per
// request.
const rateLimiterFullSweep = 10 * time.Second

// rateLimiterOverflowBuckets is how many shared buckets new keys spread over
// once the limiter is full.
const rateLimiterOverflowBuckets = 1024

type bucket struct {
	count int
	reset time.Time
}

func NewRateLimiter(maxAttempts int, window time.Duration) *RateLimiter {
	return &RateLimiter{Max: maxAttempts, Window: window, buckets: map[string]*bucket{}, maxKeys: rateLimiterMaxKeys}
}

// RateLimitDecision is the state of one fixed window after counting an attempt.
type RateLimitDecision struct {
	Allowed    bool
	Remaining  int
	ResetAfter time.Duration
	RetryAfter time.Duration
}

// Decide counts one attempt for key and reports the limiter state after that
// attempt.
func (l *RateLimiter) Decide(key string) RateLimitDecision {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	b, ok := l.buckets[key]
	// Expired buckets are swept at most once per window, so the scan cost does
	// not depend on how many requests arrive. A full limiter sweeps sooner for a
	// new key: otherwise expired buckets could keep new clients in the overflow
	// for almost another window.
	sweepEvery := max(l.Window, time.Second)
	if !ok && len(l.buckets) >= l.maxKeys {
		sweepEvery = min(sweepEvery, rateLimiterFullSweep)
	}
	if now.Sub(l.lastSweep) >= sweepEvery {
		for k, b := range l.buckets {
			if !now.Before(b.reset) {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	if !ok && len(l.buckets) >= l.maxKeys {
		b = l.overflowBucket(key, now)
	} else if !ok || !now.Before(b.reset) {
		b = &bucket{reset: now.Add(l.Window)}
		l.buckets[key] = b
	}
	decision := RateLimitDecision{ResetAfter: max(0, b.reset.Sub(now))}
	if b.count >= l.Max {
		decision.RetryAfter = decision.ResetAfter
		return decision
	}
	b.count++
	decision.Allowed = true
	decision.Remaining = l.Max - b.count
	return decision
}

// overflowBucket is the shared bucket a new key counts in while the limiter is
// full of live keys. The caller holds l.mu.
func (l *RateLimiter) overflowBucket(key string, now time.Time) *bucket {
	if now.Sub(l.fullLogged) >= max(l.Window, time.Second) {
		slog.Warn("rate limiter full; new clients share overflow buckets",
			"keys", len(l.buckets), "limit", l.Max, "window", l.Window.String())
		l.fullLogged = now
	}
	if l.overflow == nil {
		l.overflow = make([]bucket, rateLimiterOverflowBuckets)
		l.overflowSeed = maphash.MakeSeed()
	}
	b := &l.overflow[l.overflowIndex(key)]
	if !now.Before(b.reset) {
		*b = bucket{reset: now.Add(l.Window)}
	}
	return b
}

// overflowIndex is the overflow bucket key counts in.
func (l *RateLimiter) overflowIndex(key string) uint64 {
	return maphash.String(l.overflowSeed, key) % rateLimiterOverflowBuckets
}

// Allow counts one attempt for key. When the key is over its limit it returns
// false and how long until the window resets.
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	decision := l.Decide(key)
	return decision.Allowed, decision.RetryAfter
}

// Reset forgets the attempts counted for key.
func (l *RateLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}
