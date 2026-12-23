package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/releases"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

// scheduleFixture is a release of two ready drafts by one editor, and a
// scheduler worker whose deploys are counted.
type scheduleFixture struct {
	app     *fiber.App
	pool    *pgxpool.Pool
	editor  opsCaller
	user    *auth.User
	release releases.Release
	first   content.Entry
	second  content.Entry
	worker  *scheduler.Worker
	deploys *publishCallRecorder
}

func newScheduleFixture(t *testing.T) scheduleFixture {
	t.Helper()
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	suffix := uuid.NewString()[:8]
	release := releaseByPOST(t, app, editor.token, "Scheduled launch")
	first := createReleaseEntry(t, pool, editorUser, "post", "sched-first-"+suffix, "First scheduled")
	second := createReleaseEntry(t, pool, editorUser, "post", "sched-second-"+suffix, "Second scheduled")
	addToRelease(t, app, editor.token, release.ID, first.ID, http.StatusOK)
	addToRelease(t, app, editor.token, release.ID, second.ID, http.StatusOK)
	deploys := &publishCallRecorder{inner: &testdb.Notifier{}}
	setScheduledPublishing(t, pool, true)
	return scheduleFixture{
		app: app, pool: pool, editor: editor, user: editorUser, release: release,
		first: first, second: second,
		worker:  scheduler.NewWorker(pool, deploys),
		deploys: deploys,
	}
}

func setScheduledPublishing(t *testing.T, pool *pgxpool.Pool, on bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, scheduled_publishing) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET scheduled_publishing = EXCLUDED.scheduled_publishing`, on); err != nil {
		t.Fatalf("set scheduled_publishing: %v", err)
	}
}

func (f scheduleFixture) schedule(t *testing.T, token string, at time.Time, want int) []byte {
	t.Helper()
	return f.scheduleSeen(t, token, at, nil, want)
}

// scheduleSeen schedules the release as someone who last read it at seen, or
// who does not say.
func (f scheduleFixture) scheduleSeen(t *testing.T, token string, at time.Time, seen *time.Time, want int) []byte {
	t.Helper()
	status, raw := opsJSON(t, f.app, http.MethodPost, "/api/v1/admin/releases/"+f.release.ID.String()+"/schedule", token,
		map[string]any{"publish_at": at, "expected_updated_at": seen})
	if status != want {
		t.Fatalf("schedule = %d %s, want %d", status, raw, want)
	}
	return raw
}

// makeDue moves the scheduled time into the past, as if it had passed.
func (f scheduleFixture) makeDue(t *testing.T) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET publish_at = now() - interval '1 second'
		WHERE id = $1 AND publish_at IS NOT NULL`, f.release.ID); err != nil {
		t.Fatal(err)
	}
}

func (f scheduleFixture) run(t *testing.T) {
	t.Helper()
	if err := f.worker.Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("scheduler run: %v", err)
	}
}

func (f scheduleFixture) entryStatus(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var status string
	if err := f.pool.QueryRow(t.Context(), `SELECT status FROM entries WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func (f scheduleFixture) wantNothingPublished(t *testing.T) {
	t.Helper()
	for _, id := range []uuid.UUID{f.first.ID, f.second.ID} {
		if status := f.entryStatus(t, id); status == "published" {
			t.Fatalf("entry %s status = published, want nothing published", id)
		}
	}
	if n := f.deploys.count(); n != 0 {
		t.Fatalf("deploys queued = %d, want 0", n)
	}
}

func TestScheduledReleasePublishesOnTimeOnce(t *testing.T) {
	f := newScheduleFixture(t)
	at := time.Now().Add(2 * time.Minute).UTC().Truncate(time.Second)
	scheduled := decodeData[releases.Release](t, f.schedule(t, f.editor.token, at, http.StatusOK))
	if scheduled.Status != "scheduled" || scheduled.PublishAt == nil || !scheduled.PublishAt.Equal(at) {
		t.Fatalf("scheduled release status %q publish_at %v, want scheduled at %v", scheduled.Status, scheduled.PublishAt, at)
	}
	if scheduled.ScheduledBy == nil || *scheduled.ScheduledBy != f.editor.id {
		t.Fatalf("scheduled_by = %v, want %s", scheduled.ScheduledBy, f.editor.id)
	}

	f.run(t)
	f.wantNothingPublished(t)

	f.makeDue(t)
	f.run(t)
	// A run that repeats, as after a crash before River records the job,
	// publishes nothing twice.
	f.run(t)
	for _, id := range []uuid.UUID{f.first.ID, f.second.ID} {
		if status := f.entryStatus(t, id); status != "published" {
			t.Fatalf("entry %s status = %q, want published", id, status)
		}
	}
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "published" {
		t.Fatalf("release status = %q, want published", got.Status)
	}
	if n := f.deploys.count(); n != 1 {
		t.Fatalf("deploys queued = %d, want 1", n)
	}
	change := f.deploys.changes[0]
	if change.ActorID == nil || *change.ActorID != f.editor.id || !strings.Contains(change.Summary, "Scheduled launch") {
		t.Fatalf("deploy change = %+v, want the release named and the scheduling editor as actor", change)
	}
}

func TestScheduleInThePastIs422(t *testing.T) {
	f := newScheduleFixture(t)
	raw := f.schedule(t, f.editor.token, time.Now().Add(-time.Minute), http.StatusUnprocessableEntity)
	if !strings.Contains(string(raw), "publish_at") {
		t.Fatalf("past schedule body = %s, want the publish_at field named", raw)
	}
	status, raw := opsJSON(t, f.app, http.MethodPost, "/api/v1/admin/releases/"+f.release.ID.String()+"/schedule", f.editor.token, map[string]any{})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "publish_at") {
		t.Fatalf("schedule without publish_at = %d %s, want 422 on publish_at", status, raw)
	}
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "open" {
		t.Fatalf("release status = %q, want open", got.Status)
	}
}

// Scheduling decides on the entries and versions the person saw.
func TestScheduleRefusesAReleaseThatChangedSinceItWasRead(t *testing.T) {
	f := newScheduleFixture(t)
	at := time.Now().Add(time.Hour)
	seen := getRelease(t, f.app, f.editor.token, f.release.ID)

	in := content.Input{Type: "post", Slug: f.first.Slug, Lang: "en", Title: "Changed", Body: []byte(`[]`), SEO: []byte(`{}`)}
	if _, err := content.NewStore(f.pool, &testdb.Notifier{}).Save(t.Context(), f.first.ID, in, f.user, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	status, raw := opsJSON(t, f.app, http.MethodPut, "/api/v1/admin/releases/"+f.release.ID.String()+"/entries/"+f.first.ID.String(),
		f.editor.token, map[string]any{"use": "latest"})
	if status != http.StatusOK {
		t.Fatalf("use the latest version = %d %s", status, raw)
	}
	f.scheduleSeen(t, f.editor.token, at, &seen.UpdatedAt, http.StatusConflict)
	got := getRelease(t, f.app, f.editor.token, f.release.ID)
	if got.Status != "open" {
		t.Fatalf("release status = %q, want open", got.Status)
	}
	f.scheduleSeen(t, f.editor.token, at, &got.UpdatedAt, http.StatusOK)
}

func TestUnscheduledReleaseIsNotPublished(t *testing.T) {
	f := newScheduleFixture(t)
	f.schedule(t, f.editor.token, time.Now().Add(time.Minute), http.StatusOK)
	status, raw := opsJSON(t, f.app, http.MethodPost, "/api/v1/admin/releases/"+f.release.ID.String()+"/unschedule", f.editor.token, nil)
	if status != http.StatusOK {
		t.Fatalf("unschedule = %d %s", status, raw)
	}
	got := decodeData[releases.Release](t, raw)
	if got.Status != "open" || got.PublishAt != nil {
		t.Fatalf("unscheduled release status %q publish_at %v, want open with no time", got.Status, got.PublishAt)
	}
	f.makeDue(t)
	f.run(t)
	f.wantNothingPublished(t)
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "open" {
		t.Fatalf("release status after the time = %q, want open", got.Status)
	}
}

func TestScheduledRunFailsOnTrashedEntryAndSkipFailedPublishesTheRest(t *testing.T) {
	f := newScheduleFixture(t)
	f.schedule(t, f.editor.token, time.Now().Add(time.Minute), http.StatusOK)
	if _, err := content.NewStore(f.pool, &testdb.Notifier{}).SetStatus(t.Context(), f.second.ID, "trash"); err != nil {
		t.Fatal(err)
	}
	f.makeDue(t)
	f.run(t)
	f.wantNothingPublished(t)

	failed := getRelease(t, f.app, f.editor.token, f.release.ID)
	if failed.Status != "failed" || failed.FailureReason == "" {
		t.Fatalf("release status %q reason %q, want failed with a reason", failed.Status, failed.FailureReason)
	}
	trashed, _ := releaseEntry(failed.Entries, f.second.ID)
	if trashed.FailureReason != "entry is in the trash" {
		t.Fatalf("trashed entry reason = %q, want %q", trashed.FailureReason, "entry is in the trash")
	}
	if kept, _ := releaseEntry(failed.Entries, f.first.ID); kept.FailureReason != "" {
		t.Fatalf("ready entry reason = %q, want none", kept.FailureReason)
	}

	path := "/api/v1/admin/releases/" + f.release.ID.String() + "/publish"
	if status, raw := opsJSON(t, f.app, http.MethodPost, path, f.editor.token, nil); status != http.StatusConflict {
		t.Fatalf("publish without skip_failed = %d %s, want 409", status, raw)
	}
	status, raw := opsJSON(t, f.app, http.MethodPost, path, f.editor.token, map[string]any{"skip_failed": true})
	if status != http.StatusOK {
		t.Fatalf("publish skip_failed = %d %s", status, raw)
	}
	var out struct {
		Data    releases.Release   `json:"data"`
		Skipped []releases.Skipped `json:"skipped"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Skipped) != 1 || out.Skipped[0].EntryID != f.second.ID || out.Skipped[0].Reason != "entry is in the trash" {
		t.Fatalf("skipped = %+v, want only the trashed entry", out.Skipped)
	}
	if f.entryStatus(t, f.first.ID) != "published" || f.entryStatus(t, f.second.ID) != "trash" {
		t.Fatalf("entry statuses = %q, %q; want published and trash", f.entryStatus(t, f.first.ID), f.entryStatus(t, f.second.ID))
	}
	left, ok := releaseEntry(out.Data.Entries, f.second.ID)
	if out.Data.Status != "published" || !ok || left.FailureReason != "entry is in the trash" {
		t.Fatalf("release after skip_failed = %q, trashed entry %+v (present %v); want published with it left in", out.Data.Status, left, ok)
	}
}

func TestScheduledRunFailsWhenTheSchedulerCanNoLongerPublish(t *testing.T) {
	for name, revoke := range map[string]string{
		"deactivated":        `UPDATE users SET deactivated_at = now() WHERE id = $1`,
		"publishing removed": `UPDATE users SET role = 'author', can_publish = false WHERE id = $1`,
		"demoted to author":  `UPDATE users SET role = 'author' WHERE id = $1`,
		"deleted":            `DELETE FROM users WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			// A second editor schedules, so the entries' own author stays.
			scheduler, _ := releaseUser(t, f.pool, auth.RoleEditor)
			f.schedule(t, scheduler.token, time.Now().Add(time.Minute), http.StatusOK)
			if name == "demoted to author" {
				// An author may publish their own entries, so only one
				// entry, by the scheduler, stays publishable.
				if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, f.first.ID, scheduler.id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.pool.Exec(t.Context(), revoke, scheduler.id); err != nil {
				t.Fatal(err)
			}
			f.makeDue(t)
			f.run(t)
			f.wantNothingPublished(t)
			got := getRelease(t, f.app, f.editor.token, f.release.ID)
			if got.Status != "failed" || got.FailureReason != releases.ReasonSchedulerCannotPublish {
				t.Fatalf("release status %q reason %q, want failed with %q", got.Status, got.FailureReason, releases.ReasonSchedulerCannotPublish)
			}
			blocked, _ := releaseEntry(got.Entries, f.second.ID)
			if blocked.FailureReason != releases.ReasonSchedulerCannotPublish {
				t.Fatalf("entry reason = %q, want %q", blocked.FailureReason, releases.ReasonSchedulerCannotPublish)
			}
		})
	}
}

func TestDueReleaseWaitsWhileScheduledPublishingIsOff(t *testing.T) {
	f := newScheduleFixture(t)
	f.schedule(t, f.editor.token, time.Now().Add(time.Minute), http.StatusOK)
	f.makeDue(t)
	setScheduledPublishing(t, f.pool, false)
	f.run(t)
	f.wantNothingPublished(t)
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "scheduled" {
		t.Fatalf("release status while off = %q, want scheduled", got.Status)
	}
	setScheduledPublishing(t, f.pool, true)
	f.run(t)
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "published" {
		t.Fatalf("release status after turning it on = %q, want published", got.Status)
	}
	if f.entryStatus(t, f.first.ID) != "published" || f.entryStatus(t, f.second.ID) != "published" {
		t.Fatal("entries not published after scheduled publishing was turned on")
	}
}

func TestAuthorCannotScheduleAReleaseWithAnotherAuthorsEntry(t *testing.T) {
	f := newScheduleFixture(t)
	author, authorUser := releaseUser(t, f.pool, auth.RoleAuthor)
	own := createReleaseEntry(t, f.pool, authorUser, "post", "sched-own-"+uuid.NewString()[:8], "Author's own")
	addToRelease(t, f.app, f.editor.token, f.release.ID, own.ID, http.StatusOK)

	f.schedule(t, author.token, time.Now().Add(time.Minute), http.StatusForbidden)
	f.schedule(t, f.editor.token, time.Now().Add(time.Minute), http.StatusOK)
	status, raw := opsJSON(t, f.app, http.MethodPost, "/api/v1/admin/releases/"+f.release.ID.String()+"/unschedule", author.token, nil)
	if status != http.StatusForbidden {
		t.Fatalf("author unschedule = %d %s, want 403", status, raw)
	}
	if got := getRelease(t, f.app, f.editor.token, f.release.ID); got.Status != "scheduled" || *got.ScheduledBy != f.editor.id {
		t.Fatalf("release status %q scheduled_by %v, want scheduled by the editor", got.Status, got.ScheduledBy)
	}
}

func setCanPublish(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, on bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE users SET can_publish = $2 WHERE id = $1`, userID, on); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledReleaseTakesEntriesOnlyFromWhoMayPublishThem(t *testing.T) {
	f := newScheduleFixture(t)
	contributor, contributorUser := releaseUser(t, f.pool, auth.RoleContributor)
	withdrawn, withdrawnUser := releaseUser(t, f.pool, auth.RoleAuthor)
	author, authorUser := releaseUser(t, f.pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]
	draft := createReleaseEntry(t, f.pool, contributorUser, "post", "contributor-"+suffix, "Never reviewed")
	withdrawnDraft := createReleaseEntry(t, f.pool, withdrawnUser, "post", "withdrawn-"+suffix, "Never reviewed")
	authorDraft := createReleaseEntry(t, f.pool, authorUser, "post", "author-"+suffix, "By an author")
	setCanPublish(t, f.pool, withdrawn.id, false)

	// While the release is open, whoever schedules it later sees the entry.
	addToRelease(t, f.app, contributor.token, f.release.ID, draft.ID, http.StatusOK)
	if status, raw := opsJSON(t, f.app, http.MethodDelete, releaseEntryURL(f.release.ID, draft.ID, ""), contributor.token, nil); status != http.StatusNoContent {
		t.Fatalf("remove from an open release = %d %s, want 204", status, raw)
	}

	f.schedule(t, f.editor.token, time.Now().Add(time.Hour), http.StatusOK)
	addToRelease(t, f.app, contributor.token, f.release.ID, draft.ID, http.StatusForbidden)
	addToRelease(t, f.app, withdrawn.token, f.release.ID, withdrawnDraft.ID, http.StatusForbidden)
	addToRelease(t, f.app, author.token, f.release.ID, authorDraft.ID, http.StatusOK)

	f.makeDue(t)
	f.run(t)
	for _, tc := range []struct {
		id   uuid.UUID
		want string
	}{{draft.ID, "draft"}, {withdrawnDraft.ID, "draft"}, {authorDraft.ID, "published"}, {f.first.ID, "published"}} {
		if got := f.entryStatus(t, tc.id); got != tc.want {
			t.Fatalf("entry %s status = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestScheduledReleaseVersionIsChosenOnlyByWhoMayPublishTheEntry(t *testing.T) {
	for _, use := range []string{"latest", "pinned"} {
		t.Run(use, func(t *testing.T) {
			f := newScheduleFixture(t)
			contributor, contributorUser := releaseUser(t, f.pool, auth.RoleContributor)
			draft := createReleaseEntry(t, f.pool, contributorUser, "post", "swap-"+uuid.NewString()[:8], "Reviewed title")
			addToRelease(t, f.app, f.editor.token, f.release.ID, draft.ID, http.StatusOK)
			chooseVersion(t, f.app, contributor.token, f.release.ID, draft.ID, use, http.StatusOK)

			f.schedule(t, f.editor.token, time.Now().Add(time.Hour), http.StatusOK)
			saveTitle(t, content.NewStore(f.pool, &testdb.Notifier{}), draft, "Swapped title", f.user)
			chooseVersion(t, f.app, contributor.token, f.release.ID, draft.ID, use, http.StatusForbidden)
			f.makeDue(t)
			f.run(t)
			f.wantNothingPublished(t)

			f.schedule(t, f.editor.token, time.Now().Add(time.Hour), http.StatusOK)
			chooseVersion(t, f.app, f.editor.token, f.release.ID, draft.ID, use, http.StatusOK)
			f.makeDue(t)
			f.run(t)
			if got := f.entryStatus(t, draft.ID); got != "published" {
				t.Fatalf("status after the editor chose %q = %q, want published", use, got)
			}
		})
	}
}

func TestScheduledReleaseLosesEntriesOnlyToWhoMayPublishThem(t *testing.T) {
	f := newScheduleFixture(t)
	// The contributor owns the release, which lets them edit it while it is open.
	contributor, contributorUser := releaseUser(t, f.pool, auth.RoleContributor)
	draft := createReleaseEntry(t, f.pool, contributorUser, "post", "leave-"+uuid.NewString()[:8], "Reviewed title")
	addToRelease(t, f.app, f.editor.token, f.release.ID, draft.ID, http.StatusOK)
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET owner_id = $2 WHERE id = $1`, f.release.ID, contributor.id); err != nil {
		t.Fatal(err)
	}
	f.schedule(t, f.editor.token, time.Now().Add(time.Hour), http.StatusOK)
	for _, id := range []uuid.UUID{f.first.ID, draft.ID} {
		if status, raw := opsJSON(t, f.app, http.MethodDelete, releaseEntryURL(f.release.ID, id, ""), contributor.token, nil); status != http.StatusForbidden {
			t.Fatalf("contributor removes %s from a scheduled release = %d %s, want 403", id, status, raw)
		}
	}
	if status, raw := opsJSON(t, f.app, http.MethodDelete, releaseEntryURL(f.release.ID, draft.ID, ""), f.editor.token, nil); status != http.StatusNoContent {
		t.Fatalf("editor removes the entry = %d %s, want 204", status, raw)
	}
}
