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

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	count int
	reset time.Time
}

func NewRateLimiter(maxAttempts int, window time.Duration) *RateLimiter {
	return &RateLimiter{Max: maxAttempts, Window: window, buckets: map[string]*bucket{}}
}

// Allow counts one attempt for key. When the key is over its limit it returns
// false and how long until the window resets.
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if !now.Before(b.reset) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok || !now.Before(b.reset) {
		b = &bucket{reset: now.Add(l.Window)}
		l.buckets[key] = b
	}
	if b.count >= l.Max {
		return false, b.reset.Sub(now)
	}
	b.count++
	return true, 0
}

// Reset forgets the attempts counted for key.
func (l *RateLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}
