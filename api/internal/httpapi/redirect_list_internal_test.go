package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"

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
