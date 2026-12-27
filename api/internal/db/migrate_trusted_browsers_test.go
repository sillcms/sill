package db_test

import (
	"testing"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration159LeavesTheRulesAsTheyWere runs the migration over a saved rule,
// then again over a changed one, which must stay.
func TestMigration159LeavesTheRulesAsTheyWere(t *testing.T) {
	pool := testdb.Open(t)
	exec := func(sql string) error {
		_, err := pool.Exec(t.Context(), sql)
		return err
	}
	must := func(sql string) {
		t.Helper()
		if err := exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	rules := func() (got string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT concat_ws(' ', required_roles, grace_days, 'app off', app_off_since IS NOT NULL, 'passkey off', passkey_off_since IS NOT NULL, 'trust', allow_trusted_browsers)
			FROM two_factor_policy`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	up := migrationUp(t, "00159_trusted_browsers.sql")
	must(`DROP TABLE trusted_browsers`)
	must(`ALTER TABLE two_factor_policy DROP COLUMN app_off_since, DROP COLUMN passkey_off_since, DROP COLUMN allow_trusted_browsers`)
	must(`UPDATE two_factor_policy SET required_roles = '{editor}', grace_days = 14`)
	must(up)
	if got, want := rules(), "{editor} 14 app off f passkey off f trust f"; got != want {
		t.Errorf("rules = %q, want %q: both methods count and nobody can trust a browser", got, want)
	}
	must(`UPDATE two_factor_policy SET app_off_since = now(), allow_trusted_browsers = true`)
	must(up)
	if got, want := rules(), "{editor} 14 app off t passkey off f trust t"; got != want {
		t.Errorf("rules after a rerun = %q, want %q", got, want)
	}
	if err := exec(`UPDATE two_factor_policy SET passkey_off_since = now()`); !db.IsCheckViolation(err) {
		t.Errorf("turning both methods off = %v, want a check violation", err)
	}
}
