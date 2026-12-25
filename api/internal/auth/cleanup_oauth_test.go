package auth_test

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestCleanupWorkerDeletesExpiredOAuthRows(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	userID := testdb.User(t, pool, "administrator")
	clientID := "cleanup-client-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Cleanup', $2)`, clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO admin_sessions (id, token_hash, user_id, expires_at) VALUES ($1, $2, $3, now() + interval '1 hour')`, uuid.New(), []byte("cleanup-oauth-session"), userID); err != nil {
		t.Fatal(err)
	}
	scopes := []string{string(auth.CapEntriesRead)}
	inserts := map[string]string{
		"oauth_authorization_codes": `INSERT INTO oauth_authorization_codes (code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at)
			VALUES ($1, $2, $3, 'https://agent.example/callback', $4, 'challenge', $5)`,
		"oauth_authorization_states": `INSERT INTO oauth_authorization_states (state_hash, client_id, user_id, session_id, redirect_uri, scopes, code_challenge, expires_at)
			VALUES ($1, $2, $3, (SELECT id FROM admin_sessions WHERE user_id = $3), 'https://agent.example/callback', $4, 'challenge', $5)`,
		"oauth_access_tokens": `INSERT INTO oauth_access_tokens (token_hash, client_id, user_id, scopes, expires_at)
			VALUES ($1, $2, $3, $4, $5)`,
		"oauth_refresh_tokens": `INSERT INTO oauth_refresh_tokens (token_hash, family_id, client_id, user_id, scopes, expires_at)
			VALUES ($1, gen_random_uuid(), $2, $3, $4, $5)`,
	}
	remaining := map[string]string{
		"oauth_authorization_codes":  `SELECT code_hash FROM oauth_authorization_codes`,
		"oauth_authorization_states": `SELECT state_hash FROM oauth_authorization_states`,
		"oauth_access_tokens":        `SELECT token_hash FROM oauth_access_tokens`,
		"oauth_refresh_tokens":       `SELECT token_hash FROM oauth_refresh_tokens`,
	}
	expired := sha256.Sum256([]byte("expired"))
	live := sha256.Sum256([]byte("live"))
	for table, insert := range inserts {
		if _, err := pool.Exec(ctx, insert, expired[:], clientID, userID, scopes, time.Now().Add(-time.Minute)); err != nil {
			t.Fatalf("insert expired %s: %v", table, err)
		}
		if _, err := pool.Exec(ctx, insert, live[:], clientID, userID, scopes, time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("insert live %s: %v", table, err)
		}
	}

	if err := auth.NewCleanupWorker(pool, 24*time.Hour, "").Work(ctx, nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}

	for table, query := range remaining {
		var keys [][]byte
		rows, err := pool.Query(ctx, query)
		if err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		for rows.Next() {
			var key []byte
			if err := rows.Scan(&key); err != nil {
				t.Fatalf("scan %s: %v", table, err)
			}
			keys = append(keys, key)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		if len(keys) != 1 || string(keys[0]) != string(live[:]) {
			t.Errorf("%s after cleanup has %d rows, want only the unexpired one", table, len(keys))
		}
	}
}
