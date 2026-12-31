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
