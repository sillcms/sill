package netaccess_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestCounterReservesNamedAttempts(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			pool := testdb.Open(t)
			if _, err := netaccess.NewStore(pool, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
				t.Fatal(err)
			}
			c := netaccess.NewCounter(pool)
			at := time.Now().UTC()
			for i := range 1100 {
				c.Record(netaccess.Attempt{Address: fmt.Sprintf("2001:db8:0:%x::1", i), Kind: "admin", At: at, Blocked: true})
			}
			for i := range 110 {
				c.Record(netaccess.Attempt{Address: fmt.Sprintf("2001:db8:1:%x::1", i), Kind: "token", Subject: fmt.Sprintf("Builder %d", i%10), At: at, Blocked: true})
			}
			if failed {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if err := c.Flush(ctx); err == nil {
					t.Fatal("canceled flush succeeded")
				}
			}
			if c.Pending() > 1000 {
				t.Fatalf("pending = %d", c.Pending())
			}
			if err := c.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			var unnamed, named, other, total int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE subject = '' AND address <> 'other'), count(*) FILTER (WHERE subject <> ''), coalesce(sum(count) FILTER (WHERE address = 'other'),0), sum(count) FROM network_access_attempts`).Scan(&unnamed, &named, &other, &total); err != nil {
				t.Fatal(err)
			}
			if unnamed != 899 || named != 100 || other != 211 || total != 1210 {
				t.Fatalf("unnamed/named/other/total = %d/%d/%d/%d, want 899/100/211/1210", unnamed, named, other, total)
			}
		})
	}
}

func TestCounterSeparatesStoredBudgets(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := netaccess.NewStore(pool, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO network_access_attempts(address,kind,subject,day,count,blocked_count,last_at)
 SELECT 'unnamed-' || i, 'admin', '', current_date, 1, 1, now() FROM generate_series(1,8999) i`); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	at := time.Now().UTC()
	for batch := range 11 {
		for i := range 100 {
			c.Record(netaccess.Attempt{Address: fmt.Sprintf("2001:db8:%x:%x::1", batch, i), Kind: "token", Subject: fmt.Sprintf("Builder %d", i%20), At: at, Blocked: true})
		}
		c.Record(netaccess.Attempt{Address: fmt.Sprintf("198.51.100.%d", batch), Kind: "admin", At: at, Blocked: true})
		if err := c.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var unnamed, named, other, total int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE subject = '' AND address <> 'other'), count(*) FILTER (WHERE subject <> ''), sum(count) FILTER (WHERE address = 'other'), sum(count) FROM network_access_attempts`).Scan(&unnamed, &named, &other, &total); err != nil {
		t.Fatal(err)
	}
	if unnamed != 8999 || named != 1000 || other != 111 || total != 10110 {
		t.Fatalf("unnamed/named/other/total = %d/%d/%d/%d, want 8999/1000/111/10110", unnamed, named, other, total)
	}
}

func TestCounterFlushesQuicklyIntoAFullTable(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := netaccess.NewStore(pool, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO network_access_attempts(address,kind,subject,day,count,blocked_count,last_at)
 SELECT 'stored-' || i, 'admin', CASE WHEN i <= 8999 THEN '' ELSE 'Builder' END, current_date, 1, 1, now() FROM generate_series(1,9999) i`); err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	for i := range 899 {
		c.Record(netaccess.Attempt{Address: fmt.Sprintf("2001:db8:0:%x::1", i), Kind: "admin", At: time.Now().UTC(), Blocked: true})
	}
	// Counting the table once takes milliseconds, counting it for every attempt seconds.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := c.Flush(ctx); err != nil {
		t.Fatalf("flush into a full table: %v", err)
	}
}
