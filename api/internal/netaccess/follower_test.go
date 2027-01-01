package netaccess_test

import (
	"context"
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
	done := make(chan error, 2)
	go func() { done <- first.Run(ctx) }()
	go func() { done <- second.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; <-done })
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
