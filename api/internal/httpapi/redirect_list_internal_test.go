package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/redirects"
)

func TestRedirectListRefreshesAfterItsTTLAndRetriesAFailureLater(t *testing.T) {
	reads := 0
	var fail error
	l := newRedirectList(func(context.Context) ([]redirects.Redirect, error) {
		reads++
		return []redirects.Redirect{{SourcePath: "/a/", Target: strings.Repeat("b", reads)}}, fail
	})
	fail = errors.New("database down")
	if _, err := l.get(t.Context()); !errors.Is(err, fail) {
		t.Fatalf("first read = %v, want the database error", err)
	}
	fail = nil
	if _, err := l.get(t.Context()); err == nil || reads != 1 {
		t.Fatalf("read right after the failure = %v after %d table reads, want the kept error and 1", err, reads)
	}
	l.retry = 0
	for range 3 {
		if body, err := l.get(t.Context()); err != nil || !strings.Contains(string(body), `"target":"bb"`) {
			t.Fatalf("read after the failure = %s, %v, want the second read's list", body, err)
		}
	}
	if reads != 2 {
		t.Fatalf("table reads = %d, want 2", reads)
	}
	l.ttl = 0
	if body, err := l.get(t.Context()); err != nil || !strings.Contains(string(body), `"target":"bbb"`) {
		t.Fatalf("read after the TTL = %s, %v, want a new list", body, err)
	}
}

func TestRedirectListDoesNotShareACallersCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	l := newRedirectList(func(read context.Context) ([]redirects.Redirect, error) {
		cancel()
		return nil, read.Err()
	})
	if _, err := l.get(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller = %v, want context.Canceled", err)
	}
	if _, err := l.get(t.Context()); err != nil {
		t.Fatalf("next caller = %v, want its own read of the list", err)
	}
}

// A caller that waited for its turn must not leave the read less time, or a
// slow wait looks like a failing table.
func TestRedirectListReadGetsItsFullTimeAfterAWait(t *testing.T) {
	var left time.Duration
	l := newRedirectList(func(read context.Context) ([]redirects.Redirect, error) {
		deadline, _ := read.Deadline()
		left = time.Until(deadline)
		return nil, nil
	})
	l.turn <- struct{}{}
	const wait = 300 * time.Millisecond
	time.AfterFunc(wait, func() { <-l.turn })
	if _, err := l.get(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left <= redirectListTimeout-wait {
		t.Fatalf("time left for the read = %s, want about %s", left, redirectListTimeout)
	}
}
