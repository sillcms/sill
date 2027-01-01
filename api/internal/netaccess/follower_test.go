package netaccess_test

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestFollowers(t *testing.T) {
	pool := testdb.Open(t)
	var seconds atomic.Int64
	clock := func() time.Time { return time.Unix(seconds.Load(), 0) }
	s := netaccess.NewStore(pool, clock)
	first, second := netaccess.NewFollower(s, clock), netaccess.NewFollower(s, clock)
	if _, ready := first.Current(); ready {
		t.Fatal("follower ready before first read")
	}
	ctx, cancel := context.WithCancel(t.Context())
	var followers sync.WaitGroup
	followers.Go(func() { _ = first.Run(ctx) })
	followers.Go(func() { _ = second.Run(ctx) })
	t.Cleanup(func() { cancel(); followers.Wait() })
	wait := func(f *netaccess.Follower, mode string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if rule, ready := f.Current(); ready && rule.Mode == mode {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("follower did not load mode %s", mode)
	}
	wait(first, "off")
	wait(second, "off")
	inputs := []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}
	_, err := s.Save(t.Context(), "on", inputs, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	wait(first, "on")
	wait(second, "on")
	seconds.Store(600)
	for _, f := range []*netaccess.Follower{first, second} {
		if rule, ready := f.Current(); !ready || rule.Mode != "off" {
			t.Fatalf("expired rule = %+v, ready %v", rule, ready)
		}
	}
}

func TestConfiguredFollowerIsReadyWithoutTheStore(t *testing.T) {
	rule := netaccess.Rule{Mode: "on", Networks: []netaccess.Network{{ID: "203.0.113.0/28/all", Name: "Office", Range: netip.MustParsePrefix("203.0.113.0/28"), Use: "all"}}}
	follower := netaccess.NewConfiguredFollower(nil, nil, rule)
	rule.Networks[0].Name = "changed after construction"
	current, ready := follower.Current()
	if !ready || current.Mode != "on" || len(current.Networks) != 1 || current.Networks[0].Name != "Office" {
		t.Fatalf("current = %+v, ready %v, want the configured rule at once", current, ready)
	}
	if !follower.Configured() {
		t.Fatal("Configured = false, want true")
	}
	current.Networks[0].Name = "changed through Current"
	again, ready := follower.Current()
	if !ready || again.Networks[0].Name != "Office" {
		t.Fatalf("current after mutation = %+v, ready %v, want an isolated copy", again, ready)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh without a store: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- follower.Run(ctx) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
}

func TestFollowerKeepsTheRuleItHasAfterAFailedRead(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	if _, err := s.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(s, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, ready := follower.Current()
	if !ready || before.Mode != "watch" || len(before.Networks) != 1 {
		t.Fatalf("initial rule = %+v, ready %v", before, ready)
	}
	pool.Close()
	if err := follower.Refresh(t.Context()); err == nil {
		t.Fatal("a read from the closed pool succeeded")
	}
	after, ready := follower.Current()
	if !ready || after.Mode != before.Mode || len(after.Networks) != 1 || after.Networks[0].ID != before.Networks[0].ID {
		t.Fatalf("rule after the failed read = %+v, ready %v; want %+v", after, ready, before)
	}
}
