package db_test

import (
	"testing"
	"time"

	"gocms/api/internal/testdb"
)

// TestMigration156DatesWhatWasThereBefore runs the migration over a rule and an
// account stored before it, then again over later times, which must stay.
func TestMigration156DatesWhatWasThereBefore(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	saved, made := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	user := testdb.User(t, pool, "editor")
	times := func() (required, role time.Time, days int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (required_since ->> 'editor')::timestamptz, role_since, grace_days
			FROM two_factor_policy, users WHERE users.id = $1`, user).Scan(&required, &role, &days); err != nil {
			t.Fatal(err)
		}
		return required, role, days
	}
	up := migrationUp(t, "00156_two_step_deadline.sql")
	exec(`ALTER TABLE two_factor_policy DROP COLUMN grace_days, DROP COLUMN required_since`)
	exec(`ALTER TABLE users DROP COLUMN role_since, DROP COLUMN two_factor_reminded_at`)
	exec(`UPDATE two_factor_policy SET required_roles = '{editor}', updated_at = $1`, saved)
	exec(`UPDATE users SET created_at = $1`, made)
	exec(up)
	if required, role, days := times(); !required.Equal(saved) || !role.Equal(made) || days != 0 {
		t.Errorf("required since %s, role since %s, %d days; want %s, %s and 0", required, role, days, saved, made)
	}
	later := saved.AddDate(0, 1, 0)
	exec(`UPDATE two_factor_policy SET grace_days = 14, required_since = jsonb_build_object('editor', $1::timestamptz)`, later)
	exec(`UPDATE users SET role_since = $1`, later)
	exec(up)
	if required, role, days := times(); !required.Equal(later) || !role.Equal(later) || days != 14 {
		t.Errorf("after a rerun: required since %s, role since %s, %d days; want %s twice and 14", required, role, days, later)
	}
}
