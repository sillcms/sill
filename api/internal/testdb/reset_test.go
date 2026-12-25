package testdb

import "testing"

func TestResetLeavesNoRowsAndRestartsIDs(t *testing.T) {
	pool := Open(t)
	insertDeploy := func() (id int64) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status) VALUES ('succeeded') RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := insertDeploy()
	insertDeploy()
	// Reset doesn't name passkey_handles: it goes because it refers to users.
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_handles (user_id, rp_id, handle) VALUES ($1, 'example.test', decode(repeat('00', 64), 'hex'))`,
		User(t, pool, "author")); err != nil {
		t.Fatal(err)
	}

	Reset(t, pool)

	var deploys, users, handles int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM deploys), (SELECT count(*) FROM users),
		(SELECT count(*) FROM passkey_handles)`).Scan(&deploys, &users, &handles); err != nil {
		t.Fatal(err)
	}
	if deploys+users+handles != 0 {
		t.Errorf("after Reset: %d deploys, %d users, %d handles, want none", deploys, users, handles)
	}
	if again := insertDeploy(); again != first {
		t.Errorf("first deploy after Reset has id %d, want %d", again, first)
	}
}
