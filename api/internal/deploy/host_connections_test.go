package deploy_test

import (
	"context"
	"errors"
	"strings"
	"sync"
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
	creds, err := store.CredentialsForPublish(t.Context(), storedID(t, store))
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	if creds.Token != "cf-secret-token" || creds.AccountID != connection.AccountID || creds.Project != connection.Project {
		t.Errorf("Credentials = %+v, want the unsealed token with the stored account and project", creds)
	}
}

func TestHostConnectionStoreConcurrentConnectKeepsOneRow(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION host_connections_test_pause() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_sleep(0.3);
			RETURN NEW;
		END $$`); err != nil {
		t.Fatalf("create pause function: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE TRIGGER host_connections_test_pause BEFORE INSERT ON host_connections
		FOR EACH ROW EXECUTE FUNCTION host_connections_test_pause()`); err != nil {
		t.Fatalf("create pause trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS host_connections_test_pause ON host_connections`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS host_connections_test_pause()`)
	})
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}

	const attempts = 4
	type outcome struct {
		err error
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := store.Connect(t.Context(), deploy.HostConnectionInput{
				Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
			}, "cf-secret-token")
			outcomes <- outcome{err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	successes, conflicts := 0, 0
	for outcome := range outcomes {
		switch {
		case outcome.err == nil:
			successes++
		case errors.Is(outcome.err, deploy.ErrHostConnectionExists):
			conflicts++
		default:
			t.Fatalf("concurrent Connect error = %v, want success or ErrHostConnectionExists", outcome.err)
		}
	}
	rows := 0
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM host_connections`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if successes != 1 || conflicts != attempts-1 || rows != 1 {
		t.Fatalf("concurrent Connect successes=%d conflicts=%d rows=%d, want one success, %d conflicts and one row", successes, conflicts, rows, attempts-1)
	}
}

func TestHostConnectionStoreDisablesATokenItCannotOpen(t *testing.T) {
	pool := testdb.Open(t)
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}
	connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
	}, "cf-secret-token")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := store.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
		t.Fatalf("RecordPublishSuccess: %v", err)
	}
	other, err := deploy.NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore with another key: %v", err)
	}

	if _, err := other.CredentialsForPublish(t.Context(), storedID(t, other)); err == nil {
		t.Fatal("CredentialsForPublish opened a token sealed under another key")
	}
	var enabled, autoPublish bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled, auto_publish FROM host_connections`).Scan(&enabled, &autoPublish); err != nil {
		t.Fatal(err)
	}
	if enabled || autoPublish {
		t.Fatalf("unreadable connection enabled=%v auto_publish=%v, want both off", enabled, autoPublish)
	}
	marked, err := other.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if marked.Key != "unreadable" {
		t.Fatalf("unreadable connection key = %q, want unreadable", marked.Key)
	}
	// One for the first publish turning automatic publishing on, one for the mark.
	if marked.Revision != connection.Revision+2 {
		t.Fatalf("unreadable mark revision = %d, want %d because the visible state changed", marked.Revision, connection.Revision+2)
	}
	if _, err := store.CredentialsForPublish(t.Context(), storedID(t, store)); !errors.Is(err, deploy.ErrNoHostConnection) {
		t.Fatalf("publish credentials after disabling = %v, want ErrNoHostConnection", err)
	}
}

func TestHostConnectionStoreRecordsAnUploadFinishedAfterPublishingWasTurnedOff(t *testing.T) {
	pool := testdb.Open(t)
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}
	connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
	}, "cf-secret-token")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	connection, err = store.UpdateSettings(t.Context(), connection.ID, connection.Revision, connection.Restored, false, false)
	if err != nil {
		t.Fatalf("turn publishing off: %v", err)
	}

	if err := store.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
		t.Fatalf("RecordPublishSuccess for the finished upload: %v", err)
	}
	connection, err = store.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if connection.LastPublishedAt == nil || !connection.FirstPublishDone {
		t.Fatalf("finished upload state last_published_at=%v first_publish_done=%v, want both recorded", connection.LastPublishedAt, connection.FirstPublishDone)
	}
	if connection.Enabled || connection.AutoPublish {
		t.Fatalf("disabled connection enabled=%v auto_publish=%v, want both still off", connection.Enabled, connection.AutoPublish)
	}
}

func TestHostConnectionStoreWritesRefuseAChangedConnection(t *testing.T) {
	pool := testdb.Open(t)
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatalf("NewHostConnectionStore: %v", err)
	}
	connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one",
	}, "cf-secret-token")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true`); err != nil {
		t.Fatal(err)
	}

	if err := store.ReplaceToken(t.Context(), connection.ID, connection.Revision, connection.Restored, "cf-replacement"); !errors.Is(err, deploy.ErrHostConnectionChanged) {
		t.Fatalf("ReplaceToken with the old restored state = %v, want ErrHostConnectionChanged", err)
	}
	if err := store.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); !errors.Is(err, deploy.ErrHostConnectionChanged) {
		t.Fatalf("RecordPublishSuccess with the old restored state = %v, want ErrHostConnectionChanged", err)
	}
	if _, err := store.UpdateSettings(t.Context(), connection.ID, connection.Revision, connection.Restored, false, false); !errors.Is(err, deploy.ErrHostConnectionChanged) {
		t.Fatalf("UpdateSettings with the old restored state = %v, want ErrHostConnectionChanged", err)
	}
	if err := store.Disconnect(t.Context(), connection.ID, connection.Revision, connection.Restored); !errors.Is(err, deploy.ErrHostConnectionChanged) {
		t.Fatalf("Disconnect with the old restored state = %v, want ErrHostConnectionChanged", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM host_connections`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("connection rows after the refused writes = %d, want the row unchanged", rows)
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
	if err := store.ReplaceToken(t.Context(), connection.ID, connection.Revision, connection.Restored, "cf-second-token"); err != nil {
		t.Fatalf("ReplaceToken: %v", err)
	}
	creds, err := store.CredentialsForPublish(t.Context(), storedID(t, store))
	if err != nil {
		t.Fatalf("Credentials after replace: %v", err)
	}
	if creds.Token != "cf-second-token" {
		t.Errorf("token after replace = %q, want cf-second-token", creds.Token)
	}
	current, err := store.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.UpdateSettings(t.Context(), current.ID, current.Revision, current.Restored, true, false)
	if err != nil {
		t.Fatalf("UpdateSettings off: %v", err)
	}
	if updated.AutoPublish || updated.Enabled {
		t.Errorf("settings after disabling = %+v, want auto_publish false and enabled false", updated)
	}
	if _, err := store.CredentialsForPublish(t.Context(), storedID(t, store)); err == nil {
		t.Error("publish credentials of a disabled connection did not fail")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true`); err != nil {
		t.Fatalf("mark restored: %v", err)
	}
	updated, err = store.UpdateSettings(t.Context(), updated.ID, updated.Revision, true, true, true)
	if err != nil {
		t.Fatalf("UpdateSettings on: %v", err)
	}
	if !updated.AutoPublish || !updated.Enabled || updated.Restored {
		t.Errorf("settings after enabling = %+v, want publishing on and the restored mark cleared", updated)
	}
	if err := store.Disconnect(t.Context(), updated.ID, updated.Revision, updated.Restored); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if _, err := store.Connection(t.Context()); err == nil {
		t.Error("Connection after Disconnect did not fail")
	}
}
