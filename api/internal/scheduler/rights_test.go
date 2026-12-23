package scheduler_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

// The rights that count are the ones the scheduling user has when the entry is
// due. Rows are changed directly, as a change that missed the schedule would
// leave them.
func TestDueEntryNeedsASchedulerWhoMayStillPublishIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		role   string
		own    bool
		change string
		want   string
	}{
		{"an editor for someone else", "editor", false, "", "published"},
		{"an author for themselves", "author", true, "", "published"},
		{"a deactivated editor", "editor", false, `UPDATE users SET deactivated_at = now() WHERE id = $1`, "draft"},
		{"an editor whose publishing was withdrawn", "editor", false, `UPDATE users SET can_publish = false WHERE id = $1`, "draft"},
		{"an editor who became an author", "editor", false, `UPDATE users SET role = 'author' WHERE id = $1`, "draft"},
		{"an editor who became an author, own entry", "editor", true, `UPDATE users SET role = 'author' WHERE id = $1`, "published"},
		{"nobody on record", "editor", false, `UPDATE entries SET scheduled_by = NULL WHERE scheduled_by = $1`, "draft"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			by, author := testdb.User(t, pool, tc.role), testdb.User(t, pool, "author")
			if tc.own {
				author = by
			}
			id := uuid.New()
			if _, err := pool.Exec(ctx, `INSERT INTO entries
				(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
				VALUES ($1, 'post', 'due', 'en', $1, 'scheduled', 'Due', now() - interval '1 minute', $2, $3)`, id, author, by); err != nil {
				t.Fatal(err)
			}
			if tc.change != "" {
				if _, err := pool.Exec(ctx, tc.change, by); err != nil {
					t.Fatal(err)
				}
			}
			notify := &testdb.Notifier{}
			if err := scheduler.NewWorker(pool, notify).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
				t.Fatal(err)
			}
			var status string
			var version int
			if err := pool.QueryRow(ctx, `SELECT status, version FROM entries WHERE id = $1`, id).Scan(&status, &version); err != nil {
				t.Fatal(err)
			}
			if status != tc.want || version != 2 {
				t.Errorf("status = %q at version %d, want %q at 2", status, version, tc.want)
			}
			if public := len(notify.Calls()) != 0; public != (tc.want == "published") {
				t.Errorf("public change announced = %v", public)
			}
		})
	}
}
