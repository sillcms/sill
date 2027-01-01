package netaccess_test

import (
	"context"
	"fmt"
	"maps"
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

func TestCounterLastUsedAtKeepsTheLaterTime(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	_, err := s.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	first := time.Date(2027, time.January, 1, 12, 0, 0, 100000000, time.UTC)
	later := time.Date(2027, time.January, 1, 12, 0, 0, 100001000, time.UTC)
	c.Used("office", first)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.Used("office", later)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	state, err := s.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Networks[0].LastUsedAt == nil || !state.Networks[0].LastUsedAt.Equal(later) {
		t.Fatalf("last_used_at = %v, want %v", state.Networks[0].LastUsedAt, later)
	}
}

func TestCounterCapsTheStoredRows(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	if _, err := s.Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO network_access_attempts (address, kind, subject, day, count, blocked_count, last_at)
		SELECT '192.' || i / 256 || '.' || i % 256 || '.1', 'admin', '', current_date, 1, 1, now()
		FROM generate_series(1, 9999) i`); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	at := time.Now().UTC()
	c.Record(netaccess.Attempt{Address: "203.0.113.7", Kind: "admin", At: at, Blocked: true})
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM network_access_attempts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 10000 {
		t.Fatalf("rows = %d, want the 10,000-row cap", rows)
	}
	var other int
	if err := pool.QueryRow(t.Context(), `SELECT count FROM network_access_attempts WHERE address = 'other'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if other != 1 {
		t.Fatalf("other count = %d, want the new attempt", other)
	}
	var leaked bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM network_access_attempts WHERE address = '203.0.113.7')`).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked {
		t.Fatal("the 10,001st address became its own row")
	}
	c.Record(netaccess.Attempt{Address: "203.0.113.8", Kind: "admin", At: at, Blocked: true})
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*), (SELECT count FROM network_access_attempts WHERE address = 'other') FROM network_access_attempts`).Scan(&rows, &other); err != nil {
		t.Fatal(err)
	}
	if rows != 10000 || other != 2 {
		t.Fatalf("rows %d other %d, want 10,000 rows and two overflow attempts", rows, other)
	}
}

func TestCounterOverflowRowsKeepTheirReason(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	if _, err := s.Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO network_access_attempts (address, kind, subject, day, count, blocked_count, last_at)
		SELECT '192.' || i / 256 || '.' || i % 256 || '.1', 'admin', '', current_date, 1, 1, now()
		FROM generate_series(1, 9999) i`); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	at := time.Now().UTC()
	c.Record(netaccess.Attempt{Address: "203.0.113.7", Kind: "admin", At: at, Blocked: true})
	c.Record(netaccess.Attempt{Address: "203.0.113.8", Kind: "admin", At: at, Blocked: true, Reason: "gateway"})
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var rows, networkOther, gatewayOther int
	if err := pool.QueryRow(t.Context(), `SELECT count(*),
		coalesce((SELECT sum(count) FROM network_access_attempts WHERE address = 'other' AND reason = 'network'), 0),
		coalesce((SELECT sum(count) FROM network_access_attempts WHERE address = 'other' AND reason = 'gateway'), 0)
		FROM network_access_attempts`).Scan(&rows, &networkOther, &gatewayOther); err != nil {
		t.Fatal(err)
	}
	if rows != 10001 || networkOther != 1 || gatewayOther != 1 {
		t.Fatalf("rows %d network other %d gateway other %d, want 10,001 rows and one overflow attempt for each reason", rows, networkOther, gatewayOther)
	}
}

func TestCounterRunFlushesAtShutdown(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	if _, err := s.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	c.Record(netaccess.Attempt{Address: "198.51.100.7", Kind: "admin", At: time.Now().UTC(), Blocked: true})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	reported := make(chan error, 1)
	go func() {
		defer close(done)
		c.Run(ctx, time.Hour, func(err error) { reported <- err })
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("counter did not stop")
	}
	select {
	case err := <-reported:
		t.Fatalf("flush error: %v", err)
	default:
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count FROM network_access_attempts WHERE address = '198.51.100.7'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
}

// One caller usually holds a whole IPv6 /64, and could fill the table with it.
func TestCounterGroupsIPv6ByNetwork(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	if _, err := s.Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	now := time.Now().UTC()
	for _, address := range []string{"2001:db8::1", "2001:db8::2", "2001:db8:0:1::1", "::ffff:192.0.2.7", "192.0.2.7"} {
		c.Record(netaccess.Attempt{Address: address, Kind: "admin", At: now, Blocked: true})
	}
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListAttempts(t.Context(), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, row := range rows {
		got[row.Address] = row.Count
	}
	want := map[string]int64{"2001:db8::/64": 2, "2001:db8:0:1::/64": 1, "192.0.2.7": 2}
	if !maps.Equal(got, want) {
		t.Fatalf("counts = %v, want %v", got, want)
	}
}

func TestCounterKeepsNetworkAndGatewayAttemptsApart(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := netaccess.NewStore(pool, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	at := time.Now().UTC()
	c.Record(netaccess.Attempt{Address: "198.51.100.9", Kind: "admin", At: at, Blocked: true, Reason: "network"})
	c.Record(netaccess.Attempt{Address: "198.51.100.9", Kind: "admin", At: at, Blocked: true, Reason: "gateway"})
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := netaccess.NewStore(pool, nil).ListAttempts(t.Context(), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want network and gateway rows", rows)
	}
	got := map[string]int64{}
	for _, row := range rows {
		got[row.Reason] = row.Count
	}
	if got["network"] != 1 || got["gateway"] != 1 {
		t.Fatalf("counts by reason = %v, want one each", got)
	}
}

// One refused person with many addresses must not push the others off the list.
func TestCounterGivesOneNameOnlyPartOfTheRoom(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := netaccess.NewStore(pool, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	at := time.Now().UTC()
	named := func(subject string) int {
		t.Helper()
		var rows int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM network_access_attempts WHERE subject = $1`, subject).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	record := func(subject string, from, n int) {
		for i := from; i < from+n; i++ {
			c.Record(netaccess.Attempt{Address: fmt.Sprintf("198.51.%d.%d", i/256, i%256), Kind: "admin", Subject: subject, At: at, Blocked: true})
		}
	}
	record("Dana", 0, 200)
	record("Robin", 0, 1)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if dana, robin := named("Dana"), named("Robin"); dana != 20 || robin != 1 {
		t.Fatalf("after one flush Dana has %d rows and Robin %d, want 20 and 1", dana, robin)
	}
	for i := 1; i < 12; i++ {
		record("Dana", i*200, 20)
		if err := c.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	record("Robin", 1, 5)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if dana, robin := named("Dana"), named("Robin"); dana != 100 || robin != 6 {
		t.Fatalf("Dana has %d stored rows and Robin %d, want 100 and 6", dana, robin)
	}
	var total int
	if err := pool.QueryRow(t.Context(), `SELECT sum(count) FROM network_access_attempts`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if want := 200 + 1 + 11*20 + 5; total != want {
		t.Fatalf("%d attempts counted, want %d: what has no row of its own belongs to other", total, want)
	}
}
