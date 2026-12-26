package db_test

import (
	"testing"

	"gocms/api/internal/testdb"
)

// TestMigration170FindsTheAccountThatOwnsTheEmail runs the migration over
// accounts linked before it, then again after the owner changed.
func TestMigration170FindsTheAccountThatOwnsTheEmail(t *testing.T) {
	pool := testdb.Open(t)
	must := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	owners := func() (got string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(subject, ' ' ORDER BY subject), '') FROM user_identities WHERE manages_email`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	up := migrationUp(t, "00170_connected_identities.sql")
	must(`ALTER TABLE user_identities DROP COLUMN manages_email`)
	must(`INSERT INTO users (id, email, name, role, email_managed_by) VALUES
		('00000000-0000-0000-0000-000000000001', 'two@example.test', 'Two', 'editor', 'New IdP'),
		('00000000-0000-0000-0000-000000000002', 'own@example.test', 'Own', 'editor', NULL)`)
	must(`INSERT INTO user_identities (id, user_id, issuer, subject, email, created_at) VALUES
		(gen_random_uuid(), '00000000-0000-0000-0000-000000000001', 'https://old.example.test', 'two-old', 'two@example.test', now() - interval '1 day'),
		(gen_random_uuid(), '00000000-0000-0000-0000-000000000001', 'https://new.example.test', 'two-new', 'two@example.test', now()),
		(gen_random_uuid(), '00000000-0000-0000-0000-000000000002', 'https://new.example.test', 'own', 'own@example.test', now())`)
	must(up)
	if got, want := owners(), "two-new"; got != want {
		t.Errorf("accounts that own the email = %q, want %q", got, want)
	}
	must(`UPDATE user_identities SET manages_email = false`)
	must(`UPDATE user_identities SET manages_email = true WHERE subject = 'two-old'`)
	must(up)
	if got, want := owners(), "two-old"; got != want {
		t.Errorf("accounts that own the email after a rerun = %q, want %q", got, want)
	}
}
