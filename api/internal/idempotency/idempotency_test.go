package idempotency

import (
	"testing"

	"gocms/api/internal/testdb"
)

func TestAbandonWithStaleLeaseTokenKeepsNewHolder(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	userID := testdb.User(t, pool, "administrator")
	bodyHash := []byte("test body hash")

	first, err := store.Begin(t.Context(), userID, "POST", "/create", "lease-key", bodyHash)
	if err != nil {
		t.Fatalf("first begin: %v", err)
	}
	if !first.Owned {
		t.Fatal("first begin did not own the key")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE idempotency_keys SET locked_until = now() - interval '1 second'
		WHERE user_id = $1 AND method = 'POST' AND path = '/create' AND key = 'lease-key'`, userID); err != nil {
		t.Fatalf("expire first lease: %v", err)
	}
	second, err := store.Begin(t.Context(), userID, "POST", "/create", "lease-key", bodyHash)
	if err != nil {
		t.Fatalf("second begin: %v", err)
	}
	if !second.Owned {
		t.Fatal("second begin did not take over the expired key")
	}
	if first.LeaseToken == second.LeaseToken {
		t.Fatal("lease takeover reused the first lease token")
	}

	held, err := store.Abandon(t.Context(), userID, "POST", "/create", "lease-key", first.LeaseToken)
	if err != nil {
		t.Fatalf("stale abandon: %v", err)
	}
	if held {
		t.Fatal("stale abandon still held the lease")
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM idempotency_keys
		WHERE user_id = $1 AND method = 'POST' AND path = '/create' AND key = 'lease-key'`, userID).Scan(&rows); err != nil {
		t.Fatalf("count idempotency keys: %v", err)
	}
	var currentToken string
	if err := pool.QueryRow(t.Context(), `SELECT lease_token::text FROM idempotency_keys
		WHERE user_id = $1 AND method = 'POST' AND path = '/create' AND key = 'lease-key'`, userID).Scan(&currentToken); err != nil {
		t.Fatalf("read lease token: %v", err)
	}
	if rows != 1 || currentToken != second.LeaseToken.String() {
		t.Fatalf("keys after stale abandon = %d with lease %s, want one held by %s", rows, currentToken, second.LeaseToken)
	}
}
