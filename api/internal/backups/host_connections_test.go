package backups

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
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
	if err := connections.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
		t.Fatal(err)
	}
	backupID := backUp(t, s, pool)

	restoreAs(t, s, pool, admin, backupID)

	var enabled, autoPublish, restored bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled, auto_publish, restored FROM host_connections`).Scan(&enabled, &autoPublish, &restored); err != nil {
		t.Fatal(err)
	}
	if enabled || autoPublish || !restored {
		t.Fatalf("restored connection enabled=%v auto_publish=%v restored=%v, want off, off, true", enabled, autoPublish, restored)
	}
	if _, err := deploy.NewHostConnectionStore(pool, "test session encryption key"); err != nil {
		t.Fatal(err)
	}
	credentials, err := connections.CredentialsForPublish(t.Context(), &connection.ID)
	if !errors.Is(err, deploy.ErrNoHostConnection) {
		t.Fatalf("restored connection credentials = %+v, %v; want no publishable credentials", credentials, err)
	}
}
func TestRestoreKeepsAnUnreadablePublishingKeyOff(t *testing.T) {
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
	rotated, err := deploy.NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotated.CredentialsForPublish(t.Context(), &connection.ID); err == nil {
		t.Fatal("the rotated store opened the connection key")
	}
	backupID := backUp(t, s, pool)

	restoreAs(t, s, pool, admin, backupID)

	var enabled, autoPublish, restored, keyUnreadable bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled, auto_publish, restored, key_unreadable FROM host_connections`).Scan(&enabled, &autoPublish, &restored, &keyUnreadable); err != nil {
		t.Fatal(err)
	}
	if enabled || autoPublish || !restored || !keyUnreadable {
		t.Fatalf("restored unreadable connection enabled=%v auto_publish=%v restored=%v key_unreadable=%v, want off, off, true, true", enabled, autoPublish, restored, keyUnreadable)
	}
}

func TestRestoreNeverBringsAConnectionVersionBack(t *testing.T) {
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
	backupID := backUp(t, s, pool)
	shown := map[uuid.UUID]string{connection.Version: "before the key was replaced"}
	if err := connections.ReplaceToken(t.Context(), connection.ID, connection.Version, connection.Restored, "replacement-token"); err != nil {
		t.Fatal(err)
	}
	if connection, err = connections.Connection(t.Context()); err != nil {
		t.Fatal(err)
	}
	shown[connection.Version] = "after the key was replaced"

	for _, restore := range []string{"first", "second"} {
		restoreAs(t, s, pool, admin, backupID)
		if connection, err = connections.Connection(t.Context()); err != nil {
			t.Fatal(err)
		}
		if when, seen := shown[connection.Version]; seen {
			t.Errorf("version after the %s restore = %q, the one shown %s", restore, connection.Version, when)
		}
		shown[connection.Version] = "after the " + restore + " restore"
	}
	delete(shown, connection.Version)
	for version, when := range shown {
		if err := connections.Disconnect(t.Context(), connection.ID, version, connection.Restored); !errors.Is(err, deploy.ErrHostConnectionChanged) {
			t.Errorf("disconnect with the version shown %s = %v, want ErrHostConnectionChanged", when, err)
		}
	}
}

// A dump restored with scripts/restore.sh can start as a second server with the
// same key, so its connection must not upload over the live site.
func TestRestoreScriptTurnsPublishingToAHostOff(t *testing.T) {
	s, pool, _ := newTestStore(t)
	const key = "test session encryption key"
	connections, err := deploy.NewHostConnectionStore(pool, key)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connections.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev", CreatedBy: testdb.User(t, pool, "administrator"),
	}, "host-token")
	if err != nil {
		t.Fatal(err)
	}
	if err := connections.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
		t.Fatal(err)
	}
	if connection, err = connections.Connection(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, dump, err := s.fetch(t.Context(), backUp(t, s, pool))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dump) })

	for _, tc := range []struct {
		name string
		args []string
		off  bool
	}{
		{"by default", nil, true},
		{"with --keep-tokens", []string{"--keep-tokens"}, true},
		{"with --exact", []string{"--exact"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, out := runRestoreScript(t, scratchTarget(t, pool), append(tc.args, dump)...)

			copied, err := deploy.NewHostConnectionStore(target, key)
			if err != nil {
				t.Fatal(err)
			}
			got, err := copied.Connection(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if off := !got.Enabled && !got.AutoPublish && got.Restored; off != tc.off {
				t.Errorf("restored connection enabled=%v auto_publish=%v restored=%v, want it off = %v", got.Enabled, got.AutoPublish, got.Restored, tc.off)
			}
			if changed := got.Version != connection.Version; changed != tc.off {
				t.Errorf("version changed = %v, want %v", changed, tc.off)
			}
			if _, err := copied.CredentialsForPublish(t.Context(), nil); errors.Is(err, deploy.ErrNoHostConnection) != tc.off {
				t.Errorf("an automatic publish of the copy: %v, want it to get no key = %v", err, tc.off)
			}
			if said := strings.Contains(out, "publishing to a connected host is off"); said != tc.off {
				t.Errorf("output says that publishing is off = %v, want %v:\n%s", said, tc.off, out)
			}
		})
	}
}

func TestRestoreDisablesAMonitoringConnection(t *testing.T) {
	s, pool, _ := newTestStore(t)
	admin := testdb.User(t, pool, "administrator")
	connections, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connections.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("monitoring-key"), Logs: true, Metrics: true,
	}, admin)
	if err != nil {
		t.Fatal(err)
	}
	backupID := backUp(t, s, pool)

	restoreAs(t, s, pool, admin, backupID)

	var enabled, restored bool
	var version uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT enabled, restored, version FROM monitoring_connections`).Scan(&enabled, &restored, &version); err != nil {
		t.Fatal(err)
	}
	if enabled || !restored {
		t.Fatalf("restored monitoring connection enabled=%v restored=%v, want off, true", enabled, restored)
	}
	if version == connection.Version {
		t.Fatal("restore kept the monitoring connection version")
	}
}
