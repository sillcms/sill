package db_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

// migrationUp returns the statements under a migration file's "+goose Up".
func migrationUp(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile("migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	return strings.Replace(up, "-- +goose Up", "", 1)
}

// TestMigration107RevokesInvitesFromNonAdministrators builds the state a
// database holds when administrators were demoted or deactivated before
// revocation shipped, runs the migration's statement twice, and checks only
// those senders' pending invites are revoked.
func TestMigration107RevokesInvitesFromNonAdministrators(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	user := func(role string, deactivated bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		var at *time.Time
		if deactivated {
			now := time.Now()
			at = &now
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, role, deactivated_at) VALUES ($1, $2, 'u', $3, $4)`,
			id, id.String()+"@example.com", role, at); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		return id
	}
	invite := func(by *uuid.UUID, used bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		var usedAt *time.Time
		if used {
			now := time.Now()
			usedAt = &now
		}
		if _, err := pool.Exec(ctx, `INSERT INTO user_invites (id, email, role, invited_by, expires_at, email_status, used_at)
			VALUES ($1, $2, 'editor', $3, now() + interval '1 day', 'sent', $4)`,
			id, id.String()+"@example.com", by, usedAt); err != nil {
			t.Fatalf("insert invite: %v", err)
		}
		return id
	}
	admin := user("administrator", false)
	demoted := user("editor", false)
	deactivated := user("administrator", true)
	cases := map[string]struct {
		id      uuid.UUID
		revoked bool
	}{
		"active administrator": {invite(&admin, false), false},
		"demoted sender":       {invite(&demoted, false), true},
		"deactivated sender":   {invite(&deactivated, false), true},
		"used, demoted sender": {invite(&demoted, true), false},
		"sender since deleted": {invite(nil, false), false},
	}

	up := migrationUp(t, "00107_revoke_invites_from_non_administrators.sql")
	for run := 1; run <= 2; run++ {
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		for name, tc := range cases {
			var revoked bool
			if err := pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM user_invites WHERE id = $1`, tc.id).Scan(&revoked); err != nil {
				t.Fatal(err)
			}
			if revoked != tc.revoked {
				t.Errorf("run %d, %s: revoked = %v, want %v", run, name, revoked, tc.revoked)
			}
		}
	}
}
