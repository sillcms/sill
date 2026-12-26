package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// observedContext reports when a caller reaches its select on Done, so the
// test knows a waiter is attached before the renderer answers.
type observedContext struct {
	context.Context
	seen chan struct{}
	once sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.seen) })
	return c.Context.Done()
}

func waitForSectionStyles(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func readSectionStylesErr(cache *SectionStylesCache, ctx context.Context, client *http.Client, origin string) <-chan error {
	out := make(chan error, 1)
	go func() {
		_, err := cache.read(ctx, client, origin)
		out <- err
	}()
	return out
}

func TestSectionStylesConcurrentFailureIsShared(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var hits atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		http.Error(w, "renderer failed", http.StatusInternalServerError)
	}))
	var releaseOnce sync.Once
	releaseRenderer := func() { releaseOnce.Do(func() { close(release) }) }
	defer renderer.Close()
	defer releaseRenderer()

	cache := &SectionStylesCache{}
	ownerCtx, cancelOwner := context.WithCancel(context.Background())
	ownerErr := readSectionStylesErr(cache, ownerCtx, renderer.Client(), renderer.URL)
	waitForSectionStyles(t, entered, "the renderer request")

	waiterCancelCtx, cancelWaiter := context.WithCancel(context.Background())
	cancelled := &observedContext{Context: waiterCancelCtx, seen: make(chan struct{})}
	cancelledErr := readSectionStylesErr(cache, cancelled, renderer.Client(), renderer.URL)
	waitForSectionStyles(t, cancelled.seen, "the cancellable waiter")

	shared := &observedContext{Context: context.Background(), seen: make(chan struct{})}
	sharedErr := readSectionStylesErr(cache, shared, renderer.Client(), renderer.URL)
	waitForSectionStyles(t, shared.seen, "the shared waiter")

	cancelWaiter()
	select {
	case err := <-cancelledErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the cancelled waiter did not stop waiting")
	}

	cancelOwner()
	select {
	case err := <-ownerErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled owner error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the cancelled owner did not stop waiting")
	}
	select {
	case err := <-sharedErr:
		t.Fatalf("the shared fetch ended when its first caller left: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	releaseRenderer()
	select {
	case err := <-sharedErr:
		if err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("shared waiter error = %v, want the renderer failure", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the shared waiter never received the renderer failure")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("renderer reads = %d, want one shared read", got)
	}

	// A failure is not cached: the next caller asks the renderer again.
	if _, err := cache.read(context.Background(), renderer.Client(), renderer.URL); err == nil {
		t.Fatal("the repeated renderer failure was nil")
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("renderer reads after the failure = %d, want 2", got)
	}
}

// The overlap is a few instructions wide, so the race detector needs many tries.
func TestSectionStylesHitMayOverlapARefresh(t *testing.T) {
	const tries = 20000
	cache := &SectionStylesCache{until: time.Now().Add(time.Hour)}
	var group sync.WaitGroup
	group.Go(func() {
		for range tries {
			cache.mu.Lock()
			cache.styles = SectionStyles{Theme: "default", Styles: map[string][]SectionStyle{}}
			cache.mu.Unlock()
		}
	})
	for range 4 {
		group.Go(func() {
			for range tries {
				if _, err := cache.read(context.Background(), nil, ""); err != nil {
					t.Errorf("cached read: %v", err)
					return
				}
			}
		})
	}
	group.Wait()
}

func TestSectionStylesCacheCanBeForgotten(t *testing.T) {
	var hits atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		theme := "before"
		if hits.Add(1) > 1 {
			theme = "after"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"theme":"` + theme + `","styles":{}}`))
	}))
	defer renderer.Close()

	cache := &SectionStylesCache{}
	first, err := cache.read(context.Background(), renderer.Client(), renderer.URL)
	if err != nil || first.Theme != "before" {
		t.Fatalf("first read = %+v, %v, want the before theme", first, err)
	}
	forget, ok := any(cache).(interface{ Forget() })
	if !ok {
		t.Fatal("the section styles cache cannot be forgotten")
	}
	forget.Forget()
	second, err := cache.read(context.Background(), renderer.Client(), renderer.URL)
	if err != nil || second.Theme != "after" {
		t.Fatalf("read after Forget = %+v, %v, want the after theme", second, err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("renderer reads = %d, want 2", got)
	}
}

func TestSectionStylesForgetDiscardsAReadInFlight(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var hits atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := hits.Add(1) == 1
		if first {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		theme := "after"
		if first {
			theme = "before"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"theme":"` + theme + `","styles":{}}`))
	}))
	var releaseOnce sync.Once
	releaseRenderer := func() { releaseOnce.Do(func() { close(release) }) }
	defer renderer.Close()
	defer releaseRenderer()

	cache := &SectionStylesCache{}
	firstErr := readSectionStylesErr(cache, context.Background(), renderer.Client(), renderer.URL)
	waitForSectionStyles(t, entered, "the renderer request")
	cache.Forget()
	releaseRenderer()
	if err := <-firstErr; err != nil {
		t.Fatalf("first read: %v", err)
	}

	second, err := cache.read(context.Background(), renderer.Client(), renderer.URL)
	if err != nil || second.Theme != "after" {
		t.Fatalf("read after Forget = %+v, %v, want a fresh read of the after theme", second, err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("renderer reads = %d, want the discarded read and one fresh read", got)
	}
}
