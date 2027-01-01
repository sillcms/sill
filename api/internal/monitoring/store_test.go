package monitoring_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/db"
	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
	"gocms/api/internal/testdb"
)

func monitoringZeroVersion() uuid.UUID { return uuid.Nil }

func TestStoreConnectsAndReadsTheOneConnection(t *testing.T) {
	pool := testdb.Open(t)
	key := "test session encryption key"
	store, err := monitoring.NewStore(pool, key, false)
	if err != nil {
		t.Fatal(err)
	}
	createdBy := testdb.User(t, pool, "administrator")

	input := monitoring.Input{
		Label:      "Operations",
		Address:    "https://otel.example.test/",
		HeaderName: "x-api-key",
		Key:        logging.Secret("first-key"),
		Logs:       true,
		Metrics:    true,
	}
	connection, err := store.Connect(t.Context(), input, createdBy)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if connection.Label != "Operations" || connection.Address != "https://otel.example.test" || connection.HeaderName != "x-api-key" {
		t.Fatalf("connection = %+v", connection)
	}
	if !connection.Enabled || connection.Restored || !connection.Logs || !connection.Metrics || connection.Key != "saved" {
		t.Fatalf("new connection state = %+v", connection)
	}

	credentials, err := store.Credentials(t.Context())
	if err != nil {
		t.Fatalf("credentials: %v", err)
	}
	if string(credentials.Key) != "first-key" {
		t.Fatal("the unsealed key does not match the connected key")
	}

}

func TestStoreReportsNoConnectionAsNotFound(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Connection(t.Context()); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("Connection without a row = %v, want db.ErrNotFound", err)
	}
}

func TestStoreReplaceNeedsTheShownVersion(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	createdBy := testdb.User(t, pool, "administrator")
	input := monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: true,
	}
	connection, err := store.Connect(t.Context(), input, createdBy)
	if err != nil {
		t.Fatal(err)
	}

	replacement := input
	replacement.Label = "Replacement"
	replacement.Address = "https://replacement.example.test"
	replacement.Key = logging.Secret("replacement-key")
	if _, err := store.Replace(t.Context(), connection.ID, monitoringZeroVersion(), replacement); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("replace with a stale version = %v, want a conflict", err)
	}
	credentials, err := store.Credentials(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(credentials.Key) != "first-key" {
		t.Fatal("a refused replace changed the key")
	}

	replaced, err := store.Replace(t.Context(), connection.ID, connection.Version, replacement)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if replaced.Label != "Replacement" || replaced.Address != "https://replacement.example.test" || replaced.Version == connection.Version {
		t.Fatalf("replaced connection = %+v", replaced)
	}
	if !replaced.Enabled || replaced.Restored {
		t.Fatalf("a checked replacement is not on: %+v", replaced)
	}
	credentials, err = store.Credentials(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(credentials.Key) != "replacement-key" {
		t.Fatal("the replacement key was not sealed")
	}
}

func TestStoreUpdateChangesSettingsOnTheShownVersion(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: true,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}

	label, off, on := "Operations copy", false, true
	settings := monitoring.Settings{Label: &label, Metrics: &off, Enabled: &off}
	if _, err := store.Update(t.Context(), connection.ID, monitoringZeroVersion(), settings); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("update with a stale version = %v, want a conflict", err)
	}
	updated, err := store.Update(t.Context(), connection.ID, connection.Version, settings)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Label != label || !updated.Logs || updated.Metrics || updated.Enabled {
		t.Fatalf("updated connection = %+v", updated)
	}

	logsOff := false
	if _, err := store.Update(t.Context(), updated.ID, updated.Version, monitoring.Settings{Logs: &logsOff}); err == nil {
		t.Fatal("update turned both signals off")
	} else {
		validation, ok := errors.AsType[monitoring.ValidationError](err)
		if !ok || validation.Field != "logs" {
			t.Fatalf("update both signals off error = %v, want a logs validation error", err)
		}
	}

	if _, err := pool.Exec(t.Context(), `UPDATE monitoring_connections SET enabled = false, restored = true, version = gen_random_uuid()`); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	updated, err = store.Update(t.Context(), restored.ID, restored.Version, monitoring.Settings{Enabled: &on})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Enabled || updated.Restored {
		t.Fatalf("enabling after a restore = %+v, want on and not restored", updated)
	}
}

func TestStoreDeleteRemovesOnlyTheShownVersion(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: false,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), connection.ID, monitoringZeroVersion()); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("delete with a stale version = %v, want a conflict", err)
	}
	removed, err := store.Delete(t.Context(), connection.ID, connection.Version)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if removed.Label != "Operations" {
		t.Fatalf("removed connection = %+v", removed)
	}
	if _, err := store.Connection(t.Context()); !errors.Is(err, monitoring.ErrNoConnection) {
		t.Fatalf("connection after delete = %v, want ErrNoConnection", err)
	}
	if _, err := store.Credentials(t.Context()); !errors.Is(err, monitoring.ErrNoConnection) {
		t.Fatalf("credentials after delete = %v, want ErrNoConnection", err)
	}
}

func TestStoreUpdateOfARemovedConnectionIsAConflict(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := store.Update(t.Context(), monitoringZeroVersion(), monitoringZeroVersion(), monitoring.Settings{Enabled: &off}); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("update a removed connection = %v, want a conflict", err)
	}
}

func TestStoreUpdateSaysWhenTheKeyIsUnreadable(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := monitoring.NewStore(pool, "another session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	off := false
	updated, err := other.Update(t.Context(), connection.ID, connection.Version, monitoring.Settings{Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Key != "unreadable" {
		t.Fatalf("key = %q, want unreadable as GET shows it", updated.Key)
	}
}
