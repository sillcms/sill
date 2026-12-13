package httpapi

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A hung scan holds no lock: each waiter returns at its own deadline, the
// scan gets its own deadline, and the next request starts a fresh count.
func TestSitemapCounterHungScanDoesNotBlockCallers(t *testing.T) {
	var scans atomic.Int32
	var hadDeadline atomic.Bool
	c := &sitemapCounter{timeout: 200 * time.Millisecond, scan: func(ctx context.Context) (int64, error) {
		if scans.Add(1) == 1 {
			_, ok := ctx.Deadline()
			hadDeadline.Store(ok)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return 7, nil
	}}

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			start := time.Now()
			if _, err := c.count(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("count during a hung scan = %v, want the caller's deadline", err)
			}
			if waited := time.Since(start); waited > 150*time.Millisecond {
				t.Errorf("caller waited %v, want it back at its own 20ms deadline", waited)
			}
		})
	}
	wg.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for {
		n, err := c.count(t.Context())
		if err == nil {
			if n != 7 {
				t.Fatalf("count = %d, want 7", n)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("count still failing after the hung scan's timeout: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !hadDeadline.Load() {
		t.Error("the scan ran without a deadline")
	}
	if got := scans.Load(); got != 2 {
		t.Errorf("scans = %d, want 2 (one hung, one fresh)", got)
	}
}

// Concurrent callers share one scan, and later ones read the cache.
func TestSitemapCounterSharesOneScan(t *testing.T) {
	var scans atomic.Int32
	release := make(chan struct{})
	c := &sitemapCounter{timeout: time.Second, scan: func(context.Context) (int64, error) {
		scans.Add(1)
		<-release
		return 3, nil
	}}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if n, err := c.count(t.Context()); err != nil || n != 3 {
				t.Errorf("count = %d, %v, want 3", n, err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n, err := c.count(t.Context()); err != nil || n != 3 {
		t.Fatalf("cached count = %d, %v, want 3", n, err)
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("scans = %d, want 1", got)
	}
}

// A panicking scan releases its waiters with an error and is not cached.
func TestSitemapCounterPanicReleasesWaiters(t *testing.T) {
	var scans atomic.Int32
	c := &sitemapCounter{timeout: time.Second, scan: func(context.Context) (int64, error) {
		if scans.Add(1) == 1 {
			panic("boom")
		}
		return 1, nil
	}}
	if _, err := c.count(t.Context()); !errors.Is(err, errSitemapCountPanicked) {
		t.Fatalf("count = %v, want errSitemapCountPanicked", err)
	}
	if n, err := c.count(t.Context()); err != nil || n != 1 {
		t.Fatalf("count after panic = %d, %v, want 1", n, err)
	}
}
