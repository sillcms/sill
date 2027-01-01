package netaccess_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestCounterBoundsAndFlush(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	_, err := s.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	now := time.Now().UTC()
	c.Used("office", now)
	for i := range 1100 {
		c.Record(netaccess.Attempt{Address: fmt.Sprintf("198.51.%d.%d", i/256, i%256), Kind: "admin", At: now, Blocked: false})
	}
	if c.Pending() > 1000 {
		t.Fatalf("pending = %d", c.Pending())
	}
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var total, blocked, rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*), sum(count), sum(blocked_count) FROM network_access_attempts`).Scan(&rows, &total, &blocked); err != nil {
		t.Fatal(err)
	}
	if rows > 1000 || total != 1100 || blocked != 0 {
		t.Fatalf("rows %d total %d blocked %d", rows, total, blocked)
	}
	state, err := s.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Networks[0].LastUsedAt == nil {
		t.Fatal("missing last_used_at")
	}
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT sum(count) FROM network_access_attempts`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 1100 {
		t.Fatalf("second flush duplicated counts: %d", total)
	}
}
