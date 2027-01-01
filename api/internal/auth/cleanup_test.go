package auth_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestCleanupWorkerDeletesExpiredSessionsAndOldLoginHistory(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "retention@example.test", "Retention", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	now := time.Now().UTC()
	insertSession := func(expiresAt, lastSeenAt time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		tokenHash := auth.HashToken(id.String() + id.String())
		if _, err := pool.Exec(ctx, `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $5)`, id, u.ID, tokenHash[:], expiresAt, lastSeenAt); err != nil {
			t.Fatalf("insert session: %v", err)
		}
		return id
	}
	insertHistory := func(createdAt time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, user_id, email, success, created_at)
			VALUES ($1, $2, $3, true, $4)`, id, u.ID, u.Email, createdAt); err != nil {
			t.Fatalf("insert login history: %v", err)
		}
		return id
	}

	oldExpired := insertSession(now.Add(-25*time.Hour), now)
	recentExpired := insertSession(now.Add(-time.Hour), now)
	idleExpired := insertSession(now.Add(24*time.Hour), now.Add(-50*time.Hour))
	live := insertSession(now.Add(24*time.Hour), now)
	oldHistory := insertHistory(now.Add(-25 * time.Hour))
	recentHistory := insertHistory(now.Add(-23 * time.Hour))

	worker := auth.NewCleanupWorker(pool, 24*time.Hour, "")
	if err := worker.Work(ctx, nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if err := worker.Work(ctx, nil); err != nil {
		t.Fatalf("second cleanup: %v", err)
	}

	exists := func(query string, id uuid.UUID) bool {
		t.Helper()
		var one int
		err := pool.QueryRow(ctx, query, id).Scan(&one)
		return err == nil
	}
	sessionExists := func(id uuid.UUID) bool {
		return exists(`SELECT 1 FROM admin_sessions WHERE id = $1`, id)
	}
	historyExists := func(id uuid.UUID) bool {
		return exists(`SELECT 1 FROM login_history WHERE id = $1`, id)
	}
	for _, id := range []uuid.UUID{oldExpired, recentExpired, idleExpired} {
		if sessionExists(id) {
			t.Fatalf("session %s past retention still exists", id)
		}
	}
	if historyExists(oldHistory) {
		t.Fatalf("login history %s past retention still exists", oldHistory)
	}
	if !sessionExists(live) {
		t.Fatalf("live session %s was deleted", live)
	}
	if !historyExists(recentHistory) {
		t.Fatalf("login history %s inside retention was deleted", recentHistory)
	}
}

func TestCleanupWorkerKeepsLoginHistoryForTheArchive(t *testing.T) {
	ctx, pool := testPool(t)
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, email, success, created_at)
		VALUES ($1, 'archive@example.test', true, now() - interval '25 hours')`, id); err != nil {
		t.Fatalf("insert login history: %v", err)
	}
	worker := auth.NewCleanupWorker(pool, 24*time.Hour, "").KeepLoginHistoryForArchive()
	if err := worker.Work(ctx, nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM login_history WHERE id = $1)`, id).Scan(&exists); err != nil || !exists {
		t.Fatalf("login history exists = %v, %v; want it kept for archiving", exists, err)
	}
}

func TestCleanupWorkerDeletesOldNetworkAccessAttempts(t *testing.T) {
	ctx, pool := testPool(t)
	if _, err := pool.Exec(ctx, `INSERT INTO network_access (id, mode) VALUES (true, 'watch')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO network_access_attempts (address, kind, subject, day, count, blocked_count, last_at)
		VALUES ('198.51.100.7', 'admin', '', current_date - 8, 1, 1, now() - interval '8 days'),
		('198.51.100.8', 'admin', '', current_date - 6, 1, 1, now() - interval '6 days'),
		('other', 'other', '', DATE '1970-01-01', 20, 20, now())`); err != nil {
		t.Fatal(err)
	}
	if err := auth.NewCleanupWorker(pool, 24*time.Hour, "").Work(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM network_access_attempts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("network access attempt rows = %d, want the row inside seven days and the current overflow row", rows)
	}
}
