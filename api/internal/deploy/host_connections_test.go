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
	creds, err := store.Credentials(t.Context())
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	if creds.Token != "cf-secret-token" || creds.AccountID != connection.AccountID || creds.Project != connection.Project {
		t.Errorf("Credentials = %+v, want the unsealed token with the stored account and project", creds)
	}
}
