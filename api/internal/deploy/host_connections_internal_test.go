package deploy

import "testing"

func TestOpenStoredTokenDoesNotDisableAReplacedKey(t *testing.T) {
	pool := openHookTestDB(t)
	if _, err := pool.Exec(t.Context(), `TRUNCATE host_connections`); err != nil {
		t.Fatal(err)
	}
	original, err := NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connection, err := original.Connect(t.Context(), HostConnectionInput{
		Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
	}, "cf-secret-token")
	if err != nil {
		t.Fatal(err)
	}
	if err := original.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
		t.Fatal(err)
	}
	rotated, err := NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := rotated.storedCredentials(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The first publish turned automatic publishing on, which changed the version.
	connection, err = original.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := original.ReplaceToken(t.Context(), connection.ID, connection.Version, connection.Restored, "cf-replacement-token"); err != nil {
		t.Fatal(err)
	}

	if _, err := rotated.openStoredToken(t.Context(), stored); err == nil {
		t.Fatal("openStoredToken opened a token sealed under another key")
	}

	var enabled, autoPublish bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled, auto_publish FROM host_connections`).Scan(&enabled, &autoPublish); err != nil {
		t.Fatal(err)
	}
	if !enabled || !autoPublish {
		t.Fatalf("replaced connection enabled=%v auto_publish=%v, want both still on", enabled, autoPublish)
	}
	creds, err := original.CredentialsForPublish(t.Context(), &connection.ID)
	if err != nil {
		t.Fatalf("CredentialsForPublish after the replaced key survived: %v", err)
	}
	if creds.Token != "cf-replacement-token" {
		t.Fatalf("token after the unreadable copy lost the race = %q, want cf-replacement-token", creds.Token)
	}
}
