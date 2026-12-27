package db_test

import (
	"testing"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration162KeepsEveryRole runs the migration over people and invitations
// of the four built-in roles, then again over a role of the site's own.
func TestMigration162KeepsEveryRole(t *testing.T) {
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
	state := func() (got string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT concat_ws(' | ',
			(SELECT string_agg(key || ' ' || label || ' ' || array_to_string(capabilities, ','), '; ' ORDER BY key) FROM roles),
			(SELECT string_agg(email || ' ' || role, '; ' ORDER BY email) FROM users),
			(SELECT string_agg(email || ' ' || role, '; ' ORDER BY email) FROM user_invites),
			(SELECT default_role FROM oidc_policy))`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	up := migrationUp(t, "00162_roles.sql")
	must(`ALTER TABLE users DROP CONSTRAINT users_role_fkey`)
	must(`ALTER TABLE user_invites DROP CONSTRAINT user_invites_role_fkey, DROP CONSTRAINT user_invites_role_check, ALTER COLUMN role SET NOT NULL`)
	must(`ALTER TABLE oidc_policy DROP CONSTRAINT oidc_policy_default_role_fkey, DROP CONSTRAINT oidc_policy_default_role_check`)
	must(`DROP TABLE roles`)
	must(`DROP INDEX users_role_idx, user_invites_role_idx, oidc_policy_default_role_idx`)
	for table, column := range map[string]string{"users": "role", "user_invites": "role", "oidc_policy": "default_role"} {
		must(`ALTER TABLE ` + table + ` ADD CONSTRAINT ` + table + `_` + column + `_check CHECK (` + column + ` IN ('administrator', 'editor', 'author', 'contributor'))`)
	}
	// What a server without the roles table writes, before the migration and after it.
	person := func(email, role string) string {
		return `INSERT INTO users (id, email, name, role) VALUES (gen_random_uuid(), '` + email + `', 'u', '` + role + `')`
	}
	invite := func(email, role string) string {
		return `INSERT INTO user_invites (id, email, role, expires_at, email_status) VALUES (gen_random_uuid(), '` + email + `', '` + role + `', now() + interval '1 day', 'sent')`
	}
	must(person("a@example.com", "administrator"))
	must(person("b@example.com", "contributor"))
	must(invite("c@example.com", "editor"))

	must(up)
	const builtIn = `administrator Administrator ; author Author ; contributor Contributor ; editor Editor `
	if got, want := state(), builtIn+` | a@example.com administrator; b@example.com contributor | c@example.com editor | contributor`; got != want {
		t.Fatalf("after the migration:\n%s\nwant\n%s", got, want)
	}
	must(person("d@example.com", "author"))
	must(invite("e@example.com", "contributor"))

	must(`INSERT INTO roles (key, label, capabilities) VALUES ('reviewer', 'Reviewer', '{entries:read}')`)
	must(`UPDATE users SET role = 'reviewer' WHERE email = 'b@example.com'`)
	must(`UPDATE user_invites SET role = 'reviewer' WHERE email = 'c@example.com'`)
	must(`UPDATE oidc_policy SET default_role = 'reviewer'`)
	before := state()
	must(up)
	if got := state(); got != before {
		t.Errorf("after a rerun:\n%s\nwant\n%s", got, before)
	}

	if err := exec(person("f@example.com", "nobody")); !db.IsForeignKeyViolation(err) {
		t.Errorf("a person with an unknown role = %v, want a foreign key violation", err)
	}
	if err := exec(`UPDATE user_invites SET role = NULL WHERE email = 'e@example.com'`); !db.IsCheckViolation(err) {
		t.Errorf("an open invitation without a role = %v, want a check violation", err)
	}
	if err := exec(`UPDATE oidc_policy SET default_role = 'administrator'`); !db.IsCheckViolation(err) {
		t.Errorf("administrator as the default role = %v, want a check violation", err)
	}
}
