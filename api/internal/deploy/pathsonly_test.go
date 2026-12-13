package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPathsOnly(t *testing.T) {
	for _, tc := range []struct {
		tags []string
		want bool
	}{
		{nil, false},
		{[]string{PathTag("/about")}, true},
		{[]string{PathTag("/about"), PathTag("/blog/hello")}, true},
		{[]string{PathTag("/about"), "entry:1"}, false},
		{[]string{"site"}, false},
	} {
		if got := (PublishEvent{Tags: tc.tags}).PathsOnly(); got != tc.want {
			t.Errorf("PathsOnly(%v) = %v, want %v", tc.tags, got, tc.want)
		}
	}
}

// An address purge changes no content, so it fires no deploy hook and builds
// no static site; any other publish still does both.
func TestAddressPurgeSkipsHookAndStaticBuild(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	hook := NewWebhookPublisher(Settings{HookURL: server.URL})
	// No pool: a build that starts fails at once.
	static := &StaticPublisher{Active: func(context.Context) (bool, error) { return true, nil }}
	purge := PublishEvent{Tags: []string{PathTag("/about")}}
	if err := hook.Publish(t.Context(), purge); err != nil {
		t.Fatalf("hook publish: %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("deploy hook called %d times for an address purge, want 0", got)
	}
	if err := static.Publish(t.Context(), purge); err != nil {
		t.Fatalf("static publish for an address purge = %v, want no build", err)
	}

	change := PublishEvent{Tags: []string{PathTag("/about"), "entry:1"}}
	if err := hook.Publish(t.Context(), change); err != nil || calls.Load() != 1 {
		t.Fatalf("hook for a content change: err %v, calls %d; want one call", err, calls.Load())
	}
	if err := static.Publish(t.Context(), change); err == nil {
		t.Fatal("static publish for a content change did not try to build")
	}
}
