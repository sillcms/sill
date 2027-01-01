package netaccess

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/testdb"
)

func TestFollowerRetriesUntilFirstGoodRead(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	var unavailable atomic.Bool
	unavailable.Store(true)
	cfg.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		if unavailable.Load() {
			return errors.New("database unavailable")
		}
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	f := NewFollower(NewStore(pool, nil), nil)
	if err := f.Refresh(t.Context()); err == nil {
		t.Fatal("first read succeeded during outage")
	}
	delays := make(chan time.Duration, 1)
	tick := make(chan time.Time)
	f.after = func(d time.Duration) <-chan time.Time { delays <- d; return tick }
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var runErr error
	wg.Go(func() { runErr = f.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("Run = %v", runErr)
		}
	}()
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second} {
		select {
		case got := <-delays:
			if got != want {
				t.Fatalf("retry delay = %s, want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("missing retry")
		}
		if _, ready := f.Current(); ready {
			t.Fatal("failed read made follower ready")
		}
		tick <- time.Now()
	}
	select {
	case got := <-delays:
		if got != 30*time.Second {
			t.Fatalf("capped delay = %s", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("missing capped retry")
	}
	unavailable.Store(false)
	tick <- time.Now()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if rule, ready := f.Current(); ready {
			if rule.Mode != "off" {
				t.Fatalf("rule = %+v", rule)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("follower did not recover")
		}
		time.Sleep(time.Millisecond)
	}
}
