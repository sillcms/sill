package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/riverqueue/river"
)

func TestPathsOnly(t *testing.T) {
	for _, tc := range []struct {
		addressPurge bool
		tags         []string
		want         bool
	}{
		{false, nil, false},
		{true, nil, true},
		{true, []string{PathTag("/about")}, true},
		{true, []string{PathTag("/about"), PathTag("/blog/hello")}, true},
		{true, []string{PathTag("/about"), "entry:1"}, false},
		{false, []string{PathTag("/about")}, false},
		{false, []string{"site"}, false},
	} {
		if got := (PublishEvent{AddressPurge: tc.addressPurge, Tags: tc.tags}).PathsOnly(); got != tc.want {
			t.Errorf("PathsOnly(%v, %v) = %v, want %v", tc.addressPurge, tc.tags, got, tc.want)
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
	purge := PublishEvent{AddressPurge: true, Tags: []string{PathTag("/about")}}
	if err := hook.Publish(t.Context(), purge); err != nil {
		t.Fatalf("hook publish: %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("deploy hook called %d times for an address purge, want 0", got)
	}
	if err := static.Publish(t.Context(), purge); err != nil {
		t.Fatalf("static publish for an address purge = %v, want no build", err)
	}

	change := PublishEvent{AddressPurge: true, Tags: []string{PathTag("/about"), "entry:1"}}
	if err := hook.Publish(t.Context(), change); err != nil || calls.Load() != 1 {
		t.Fatalf("hook for a content change: err %v, calls %d; want one call", err, calls.Load())
	}
	if err := static.Publish(t.Context(), change); err == nil {
		t.Fatal("static publish for a content change did not try to build")
	}
}

// A manual deploy is a full publish even when the only pending tags it drains
// are an address purge's path tags.
func TestManualDeployDrainingPathTagsCallsHook(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatal(err)
	}
	seedTags(t, pool, PathTag("/about"))

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	worker := NewWorker(pool, Settings{HookURL: server.URL}, NewWebhookPublisher(Settings{HookURL: server.URL}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "manual"}}); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("deploy hook called %d times for a manual deploy, want 1", got)
	}
}
