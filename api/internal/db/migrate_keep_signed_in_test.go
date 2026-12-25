package db_test

import (
	"testing"

	"gocms/api/internal/testdb"
)

// TestMigration148AllowsKeepingOnTheDefaultTimesOnly runs the migration over
// policies stored before it, then again over the opposite choice, which must stay.
func TestMigration148AllowsKeepingOnTheDefaultTimesOnly(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	allowed := func() (on bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT allow_keep_signed_in FROM session_policy`).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on
	}
	up := migrationUp(t, "00148_keep_signed_in_and_sign_in_alerts.sql")
	for _, tt := range []struct {
		name           string
		idle, absolute int
		want           bool
	}{
		{"never changed", 7200, 86400, true},
		{"longer", 28800, 259200, false},
		{"longer when idle", 14400, 86400, false},
		{"longer in all", 7200, 172800, false},
		{"stricter when idle", 3600, 86400, false},
		{"stricter in all", 7200, 43200, false},
		{"stricter when idle, longer in all", 3600, 2592000, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			exec(`ALTER TABLE session_policy DROP COLUMN allow_keep_signed_in`)
			exec(`UPDATE session_policy SET idle_seconds = $1, absolute_seconds = $2`, tt.idle, tt.absolute)
			exec(up)
			if got := allowed(); got != tt.want {
				t.Errorf("allow_keep_signed_in = %v, want %v", got, tt.want)
			}
			exec(`UPDATE session_policy SET allow_keep_signed_in = $1`, !tt.want)
			exec(up)
			if got := allowed(); got == tt.want {
				t.Error("a rerun replaced the administrator's choice")
			}
		})
	}
}
