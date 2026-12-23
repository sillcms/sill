package scheduler_test

import (
	"context"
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

// An entry nobody can publish does not wait for an approval that would not help
// it. One with a scheduler who may publish it does.
func TestDueEntryWithoutApprovalWaitsOnlyForAValidScheduler(t *testing.T) {
	for _, tc := range []struct {
		name, change, want string
		version            int
	}{
		{"an editor", "", "scheduled", 1},
		{"nobody on record", `UPDATE entries SET scheduled_by = NULL WHERE scheduled_by = $1`, "draft", 2},
		{"an editor whose publishing was withdrawn", `UPDATE users SET can_publish = false WHERE id = $1`, "draft", 2},
		{"a deactivated editor", `UPDATE users SET deactivated_at = now() WHERE id = $1`, "draft", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			by, id := testdb.User(t, pool, "editor"), uuid.New()
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO site_settings (id, require_approval) VALUES (true, true) ON CONFLICT (id) DO UPDATE SET require_approval = true`)
			t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`) })
			exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, publish_at, scheduled_by)
				VALUES ($1, 'post', 'due', 'en', $1, 'scheduled', 'Due', now() - interval '1 minute', $2)`, id, by)
			if tc.change != "" {
				exec(tc.change, by)
			}
			if err := scheduler.NewWorker(pool, &testdb.Notifier{}).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
				t.Fatal(err)
			}
			var status string
			var version int
			if err := pool.QueryRow(ctx, `SELECT status, version FROM entries WHERE id = $1`, id).Scan(&status, &version); err != nil {
				t.Fatal(err)
			}
			if status != tc.want || version != tc.version {
				t.Errorf("status = %q at version %d, want %q at %d", status, version, tc.want, tc.version)
			}
		})
	}
}
