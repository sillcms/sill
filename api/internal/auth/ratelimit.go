package auth

import (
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
	// overflow is shared by every new key while buckets is full, so a flood of
	// fresh keys is limited as one client and evicts nobody's count.
	overflow *bucket
}

// rateLimiterMaxKeys is the live-key cap, the same as the front door's public
// API limiter.
const rateLimiterMaxKeys = 100_000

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
	// Expired buckets are swept at most once per window, so the scan cost does
	// not depend on how many requests arrive.
	if now.Sub(l.lastSweep) >= max(l.Window, time.Second) {
		for k, b := range l.buckets {
			if !now.Before(b.reset) {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b, ok := l.buckets[key]
	if !ok && len(l.buckets) >= l.maxKeys {
		// Full of live keys: new ones share the overflow bucket.
		b = l.overflow
		if b == nil || !now.Before(b.reset) {
			b = &bucket{reset: now.Add(l.Window)}
			l.overflow = b
		}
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
