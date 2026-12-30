package deploy_test

import (
	"strings"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestHostConnectionStoreSealsTheTokenAtRest(t *testing.T) {
	pool := testdb.Open(t)
	user := testdb.User(t, pool, "administrator")
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}
	connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", Label: "Cloudflare Pages", AccountID: "0123456789abcdef0123456789abcdef",
		Project: "site-one", ProjectID: "project-id-one", Address: "https://site-one.pages.dev", CreatedBy: user,
	}, "cf-secret-token")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if connection.Key != "saved" || connection.Project != "site-one" || !connection.Enabled || connection.Restored {
		t.Errorf("connection = %+v, want a saved enabled key on site-one", connection)
	}
	var sealed string
	if err := pool.QueryRow(t.Context(), `SELECT encode(token_sealed, 'escape') FROM host_connections`).Scan(&sealed); err != nil {
		t.Fatalf("read sealed token: %v", err)
	}
	if sealed == "" || strings.Contains(sealed, "cf-secret-token") {
		t.Errorf("token_sealed = %q, want ciphertext without the token", sealed)
	}
	creds, err := store.CredentialsForPublish(t.Context(), true)
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	if creds.Token != "cf-secret-token" || creds.AccountID != connection.AccountID || creds.Project != connection.Project {
		t.Errorf("Credentials = %+v, want the unsealed token with the stored account and project", creds)
	}
}

func TestHostConnectionStoreReplaceSettingsAndDisconnect(t *testing.T) {
	pool := testdb.Open(t)
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}
	connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
	}, "cf-first-token")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if connection.Project != "site-one" {
		t.Fatalf("connected project = %q, want site-one", connection.Project)
	}
	if err := store.ReplaceToken(t.Context(), "cf-second-token"); err != nil {
		t.Fatalf("ReplaceToken: %v", err)
	}
	creds, err := store.CredentialsForPublish(t.Context(), true)
	if err != nil {
		t.Fatalf("Credentials after replace: %v", err)
	}
	if creds.Token != "cf-second-token" {
		t.Errorf("token after replace = %q, want cf-second-token", creds.Token)
	}
	updated, err := store.UpdateSettings(t.Context(), true, false)
	if err != nil {
		t.Fatalf("UpdateSettings off: %v", err)
	}
	if updated.AutoPublish || updated.Enabled {
		t.Errorf("settings after disabling = %+v, want auto_publish false and enabled false", updated)
	}
	if _, err := store.CredentialsForPublish(t.Context(), true); err == nil {
		t.Error("publish credentials of a disabled connection did not fail")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true`); err != nil {
		t.Fatalf("mark restored: %v", err)
	}
	updated, err = store.UpdateSettings(t.Context(), true, true)
	if err != nil {
		t.Fatalf("UpdateSettings on: %v", err)
	}
	if !updated.AutoPublish || !updated.Enabled || updated.Restored {
		t.Errorf("settings after enabling = %+v, want publishing on and the restored mark cleared", updated)
	}
	if err := store.Disconnect(t.Context()); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if _, err := store.Connection(t.Context()); err == nil {
		t.Error("Connection after Disconnect did not fail")
	}
}
