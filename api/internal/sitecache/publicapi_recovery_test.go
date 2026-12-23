package sitecache

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
)

const recoveryPath = "/api/public/v1/languages"

// publicAPINode is one server on a shared Redis: its own store, gate and front
// door, reconciled from the durable generations the way a start, a LISTEN
// reconnect or a Redis recovery reconciles them.
type publicAPINode struct {
	t        *testing.T
	listener *NotifyListener
	get      func() (cached bool)
}

func startPublicAPINode(t *testing.T, pool *pgxpool.Pool, server *fakeRedis) *publicAPINode {
	t.Helper()
	store := newRedisStore(server)
	node := &publicAPINode{t: t, listener: &NotifyListener{Pool: pool, Store: store, PurgeGate: store.PurgeGate()}}
	node.recover()
	var hits atomic.Int64
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &atomic.Bool{}), func(c *Config) {
		c.Cache, c.PurgeGate = store, store.PurgeGate()
	})
	node.get = func() bool {
		t.Helper()
		before := hits.Load()
		if status, _, _ := request(t, app, http.MethodGet, recoveryPath, nil); status != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", recoveryPath, status)
		}
		return hits.Load() == before
	}
	return node
}

func (n *publicAPINode) recover() {
	n.t.Helper()
	applier, _ := n.listener.generationApplier()
	n.listener.PurgeGate.block()
	if err := n.listener.reconcileDurable(n.t.Context(), applier); err != nil {
		n.t.Fatalf("reconcile: %v", err)
	}
}

func recordPurgedTags(t *testing.T, pool *pgxpool.Pool, tags ...string) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return deploy.RecordTagsTx(t.Context(), tx, tags)
	}); err != nil {
		t.Fatalf("record %v: %v", tags, err)
	}
}

func execPurgeSQL(t *testing.T, pool *pgxpool.Pool, query string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func TestPublicAPICacheAfterRecovery(t *testing.T) {
	path := deploy.PathTag("/about")
	// pruneContentTags records enough address purges for a prune to drop every
	// content tag.
	pruneContentTags := func(t *testing.T, pool *pgxpool.Pool) {
		t.Helper()
		paths := make([]string, deploy.PurgeGenerationsKept)
		for i := range paths {
			paths[i] = deploy.PathTag(fmt.Sprintf("/page-%d", i))
		}
		recordPurgedTags(t, pool, paths...)
		if _, err := deploy.PrunePurgeGenerations(t.Context(), pool, deploy.PurgeGenerationsKept, deploy.PurgeGenerationsBatch); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(t *testing.T, pool *pgxpool.Pool, event deploy.PublishEvent) {
		t.Helper()
		// Nobody listens on this channel: every server misses the broadcast.
		channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if err := (CachePublisher{Pool: pool, Channel: channel}).Publish(t.Context(), event); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
	for _, tc := range []struct {
		name string
		// before runs before the response is cached, change after it.
		before, change func(t *testing.T, pool *pgxpool.Pool)
		cached         bool
	}{
		{
			name: "address purge keeps it",
			before: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
				publish(t, pool, deploy.PublishEvent{Tags: []string{"entry:1"}})
			},
			change: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, path)
				publish(t, pool, deploy.PublishEvent{AddressPurge: true, Tags: []string{path}})
			},
			cached: true,
		},
		{
			name: "content change clears it before its publish runs",
			change: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
			},
		},
		{
			name:   "republish without content tags clears it",
			before: func(t *testing.T, pool *pgxpool.Pool) { recordPurgedTags(t, pool, "entry:1") },
			change: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, path)
				publish(t, pool, deploy.PublishEvent{Reason: "manual"})
			},
		},
		{
			name: "address purge keeps it on an upgraded table without the row",
			before: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
				execPurgeSQL(t, pool, `DELETE FROM purge_generations WHERE tag = 'public-api'`)
			},
			change: func(t *testing.T, pool *pgxpool.Pool) { recordPurgedTags(t, pool, path) },
			cached: true,
		},
		{
			name: "older server's change after a newer server's publish clears it",
			before: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
				publish(t, pool, deploy.PublishEvent{Tags: []string{"entry:1"}})
			},
			// An older server moves the content tags' rows and not public-api's.
			change: func(t *testing.T, pool *pgxpool.Pool) { recordPurgedTags(t, pool, "entry:1") },
		},
		{
			name: "address purge keeps a response newer than the pruned rows",
			before: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
				pruneContentTags(t, pool)
			},
			change: func(t *testing.T, pool *pgxpool.Pool) { recordPurgedTags(t, pool, deploy.PathTag("/other")) },
			cached: true,
		},
		{
			name: "pruned content change clears it",
			change: func(t *testing.T, pool *pgxpool.Pool) {
				recordPurgedTags(t, pool, "entry:1")
				pruneContentTags(t, pool)
			},
		},
		{
			name:   "first address purge of a site that never published keeps it",
			change: func(t *testing.T, pool *pgxpool.Pool) { recordPurgedTags(t, pool, path) },
			cached: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := notifyTestPool(t)
			execPurgeSQL(t, pool, `DELETE FROM purge_generations`)
			if tc.before != nil {
				tc.before(t, pool)
			}
			server := newFakeRedis()
			node := startPublicAPINode(t, pool, server)
			if node.get() {
				t.Fatal("first request was served from an empty cache")
			}
			if !node.get() {
				t.Fatal("second request was not served from the cache")
			}
			tc.change(t, pool)

			node.recover()
			reconnected := node.get()
			if reconnected != tc.cached {
				t.Errorf("response served from the cache after a reconnect = %v, want %v", reconnected, tc.cached)
			}
			// A cleared response was rendered again by the request above, at the
			// current generation, so any other server may serve it.
			if !startPublicAPINode(t, pool, server).get() {
				t.Error("current response not served from the cache by a restarted server")
			}
		})
	}
}

func TestPublicAPICacheAfterABroadcast(t *testing.T) {
	pool := notifyTestPool(t)
	execPurgeSQL(t, pool, `DELETE FROM purge_generations`)
	node := startPublicAPINode(t, pool, newFakeRedis())
	node.get()
	applier, _ := node.listener.generationApplier()
	purge := func(event deploy.PublishEvent) {
		t.Helper()
		recordPurgedTags(t, pool, event.Tags...)
		generation, err := deploy.LatestPurgeGeneration(t.Context(), pool)
		if err != nil {
			t.Fatal(err)
		}
		if err := node.listener.purgeDurableWithRetry(t.Context(), applier, EventTags(event), generation); err != nil {
			t.Fatal(err)
		}
	}
	path := deploy.PathTag("/about")
	purge(deploy.PublishEvent{AddressPurge: true, Tags: []string{path}, ChangedAt: time.Now()})
	if !node.get() {
		t.Fatal("address purge cleared the public API cache")
	}
	purge(deploy.PublishEvent{Tags: []string{"entry:1"}, ChangedAt: time.Now()})
	if node.get() {
		t.Fatal("publish left the public API cache in place")
	}
}
