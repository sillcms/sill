package netaccess_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestFollowerListensWithPoolSettings(t *testing.T) {
	seed := testdb.Open(t)
	pool, err := pgxpool.New(t.Context(), seed.Config().ConnString()+"&pool_max_conns=3&application_name=nleft-listener")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := netaccess.NewStore(pool, nil)
	follower := netaccess.NewFollower(store, nil)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var runErr error
	wg.Go(func() { runErr = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("Run = %v", runErr)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var listening bool
		if err := seed.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name = 'nleft-listener' AND query = 'LISTEN network_access' AND state = 'idle')`).Scan(&listening); err != nil {
			t.Fatal(err)
		}
		if listening {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listener did not connect within ten seconds with pool_max_conns")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := store.Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		if rule, ready := follower.Current(); ready && rule.Mode == "watch" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("notification did not arrive within ten seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
