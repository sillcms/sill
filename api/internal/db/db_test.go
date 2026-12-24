package db_test

import (
	"testing"
	"time"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestOpenSizesThePool(t *testing.T) {
	base := testdb.Open(t).Config().ConnString()

	cfg := open(t, base).Config()
	if cfg.MaxConns != 20 || cfg.MaxConnIdleTime != 5*time.Minute || cfg.MaxConnLifetimeJitter != 10*time.Minute {
		t.Errorf("defaults = %d connections, idle %s, jitter %s; want 20, 5m, 10m",
			cfg.MaxConns, cfg.MaxConnIdleTime, cfg.MaxConnLifetimeJitter)
	}

	set := withParam(t, base, "pool_max_conns", "7")
	set = withParam(t, set, "pool_max_conn_idle_time", "2m")
	set = withParam(t, set, "pool_max_conn_lifetime_jitter", "3s")
	cfg = open(t, set).Config()
	if cfg.MaxConns != 7 || cfg.MaxConnIdleTime != 2*time.Minute || cfg.MaxConnLifetimeJitter != 3*time.Second {
		t.Errorf("from the URL = %d connections, idle %s, jitter %s; want 7, 2m, 3s",
			cfg.MaxConns, cfg.MaxConnIdleTime, cfg.MaxConnLifetimeJitter)
	}
}

func TestOpenSetsSessionTimeouts(t *testing.T) {
	base := testdb.Open(t).Config().ConnString()
	for _, tc := range []struct{ name, url, lock, idle string }{
		{"defaults", base, "10s", "1min"},
		{"lock timeout from the URL", withParam(t, base, "lock_timeout", "2s"), "2s", "1min"},
		{"turned off in the URL", withParam(t, base, "options", "-cidle_in_transaction_session_timeout=0"), "10s", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lock, idle string
			if err := open(t, tc.url).QueryRow(t.Context(), `SELECT current_setting('lock_timeout'),
				current_setting('idle_in_transaction_session_timeout')`).Scan(&lock, &idle); err != nil {
				t.Fatal(err)
			}
			if lock != tc.lock || idle != tc.idle {
				t.Errorf("lock_timeout %s, idle_in_transaction_session_timeout %s; want %s, %s", lock, idle, tc.lock, tc.idle)
			}
		})
	}
}

// TestLockSessionOutwaitsTheLockTimeout covers a second static build or backup
// that has to wait minutes for the first.
func TestLockSessionOutwaitsTheLockTimeout(t *testing.T) {
	const key int64 = 298298298
	pool := open(t, withParam(t, testdb.Open(t).Config().ConnString(), "lock_timeout", "100"))
	first, err := db.LockSession(t.Context(), pool, key)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		second, err := db.LockSession(t.Context(), pool, key)
		if err == nil {
			db.CloseSession(second)
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Errorf("second session did not wait: err = %v", err)
		db.CloseSession(first)
		return
	case <-time.After(500 * time.Millisecond):
	}
	db.CloseSession(first)
	if err := <-done; err != nil {
		t.Errorf("second session after the release: %v", err)
	}
}
