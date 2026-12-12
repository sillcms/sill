package backups

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

// A restore brings back entries with the trashed_at they had in the backup,
// since pg_restore loads rows before it creates the trigger that sets it.
// restartTrashClock must give them a fresh 30 days, or the purge deletes an
// entry restored to recover it again.
func TestRestartTrashClockGivesRestoredTrashFreshDays(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	trashed, draft := uuid.New(), uuid.New()
	for id, status := range map[uuid.UUID]string{trashed: "trash", draft: "draft"} {
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
			VALUES ($1, 'post', $2, 'en', $1, $3, 'Restored')`, id, "restored-"+status, status); err != nil {
			t.Fatalf("insert %s: %v", status, err)
		}
	}
	testdb.BackdateTrash(t, pool, trashed, 45)

	if err := restartTrashClock(ctx, pool); err != nil {
		t.Fatalf("restart trash clock: %v", err)
	}

	var trashedAt, draftAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT (SELECT trashed_at FROM entries WHERE id = $1), (SELECT trashed_at FROM entries WHERE id = $2)`,
		trashed, draft).Scan(&trashedAt, &draftAt); err != nil {
		t.Fatal(err)
	}
	if trashedAt == nil || time.Since(*trashedAt) > time.Minute {
		t.Errorf("restored trash trashed_at = %v, want about now", trashedAt)
	}
	if draftAt != nil {
		t.Errorf("draft trashed_at = %v, want NULL", draftAt)
	}
}
