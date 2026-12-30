package backups

import (
	"errors"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestRestoreDisablesAPublishingHostConnection(t *testing.T) {
	s, pool, _ := newTestStore(t)
	admin := testdb.User(t, pool, "administrator")
	connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connections.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev", CreatedBy: admin,
	}, "host-token")
	if err != nil {
		t.Fatal(err)
	}
	if err := connections.RecordManualPublish(t.Context(), connection.ID, connection.Restored); err != nil {
		t.Fatal(err)
	}
	backupID := backUp(t, s, pool)

	restoreAs(t, s, pool, admin, backupID)

	var enabled, autoPublish, restored bool
	var revision int
	if err := pool.QueryRow(t.Context(), `SELECT enabled, auto_publish, restored, revision FROM host_connections`).Scan(&enabled, &autoPublish, &restored, &revision); err != nil {
		t.Fatal(err)
	}
	if enabled || autoPublish || !restored {
		t.Fatalf("restored connection enabled=%v auto_publish=%v restored=%v, want off, off, true", enabled, autoPublish, restored)
	}
	if revision != connection.Revision+1 {
		t.Fatalf("restored connection revision = %d, want %d because the restored-off state is a visible write", revision, connection.Revision+1)
	}
	if _, err := deploy.NewHostConnectionStore(pool, "test session encryption key"); err != nil {
		t.Fatal(err)
	}
	credentials, err := connections.CredentialsForPublish(t.Context(), true)
	if !errors.Is(err, deploy.ErrNoHostConnection) {
		t.Fatalf("restored connection credentials = %+v, %v; want no publishable credentials", credentials, err)
	}
}
