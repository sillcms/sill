package scheduler_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

func TestWorkerPublishesOnlyDueEntries(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	dueID, futureID := uuid.New(), uuid.New()
	dueGroup, futureGroup := uuid.New(), uuid.New()
	authorID := testdb.User(t, pool, "author")
	_, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', 'due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $5, $5),
		       ($3, 'post', 'future', 'en', $4, 'scheduled', 'Future', now() + interval '1 hour', $5, $5)`,
		dueID, dueGroup, futureID, futureGroup, authorID)
	if err != nil {
		t.Fatalf("insert scheduled entries: %v", err)
	}

	store := content.NewStore(pool, &testdb.Notifier{})
	entries, _, err := store.ListPublishedKeyset(ctx, "en", "post", 100, 0, nil, content.Fallback{})
	if err != nil || len(entries) != 0 {
		t.Fatalf("scheduled ListPublishedKeyset len/error = %d/%v, want 0/nil", len(entries), err)
	}
	if _, _, _, err := store.GetPublished(ctx, "post", "en", "due", content.Fallback{}); !errors.Is(err, content.ErrNotFound) {
		t.Fatalf("scheduled GetPublished error = %v, want ErrNotFound", err)
	}

	worker := scheduler.NewWorker(pool, &testdb.Notifier{})
	job := &river.Job[scheduler.PublishDueArgs]{Args: scheduler.PublishDueArgs{}}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("second run: %v", err)
	}

	var dueStatus, futureStatus string
	var duePublishedAt, duePublishAt time.Time
	var draftID *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT status, published_at, publish_at, draft_id FROM entries WHERE id = $1`, dueID).
		Scan(&dueStatus, &duePublishedAt, &duePublishAt, &draftID); err != nil {
		t.Fatalf("read due entry: %v", err)
	}
	if draftID == nil {
		t.Error("the entry kept the draft_id it had before it was published")
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, futureID).Scan(&futureStatus); err != nil {
		t.Fatalf("read future entry: %v", err)
	}
	if dueStatus != "published" || !duePublishedAt.Equal(duePublishAt) {
		t.Fatalf("due status/published_at = %q/%v, want published/%v", dueStatus, duePublishedAt, duePublishAt)
	}
	if futureStatus != "scheduled" {
		t.Fatalf("future status = %q, want scheduled", futureStatus)
	}

	wantTags := map[string]bool{
		"entry:" + dueID.String(): true, "group:" + dueGroup.String(): true,
		"list:post:en": true, "lang:en": true,
	}
	rows, err := pool.Query(ctx, `SELECT tag FROM pending_publish_tags`)
	if err != nil {
		t.Fatalf("query tags: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			t.Fatalf("scan tag: %v", err)
		}
		delete(wantTags, tag)
	}
	if len(wantTags) != 0 {
		t.Fatalf("missing pending tags: %v", wantTags)
	}
}

func TestWorkerWaitsWhileScheduledPublishingIsOff(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	id := uuid.New()
	authorID := testdb.User(t, pool, "author")
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', 'paused', 'en', $2, 'scheduled', 'Paused', now() - interval '1 minute', $3, $3)`,
		id, uuid.New(), authorID); err != nil {
		t.Fatalf("insert scheduled entry: %v", err)
	}
	setScheduling := func(on bool) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO site_settings (id, scheduled_publishing) VALUES (true, $1)
			ON CONFLICT (id) DO UPDATE SET scheduled_publishing = EXCLUDED.scheduled_publishing`, on); err != nil {
			t.Fatalf("set scheduled_publishing: %v", err)
		}
	}
	status := func() string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatalf("read status: %v", err)
		}
		return s
	}
	worker := scheduler.NewWorker(pool, &testdb.Notifier{})
	job := &river.Job[scheduler.PublishDueArgs]{}

	setScheduling(false)
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("work while off: %v", err)
	}
	if got := status(); got != "scheduled" {
		t.Fatalf("status while scheduled publishing is off = %q, want scheduled", got)
	}

	setScheduling(true)
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("work after turning on: %v", err)
	}
	if got := status(); got != "published" {
		t.Fatalf("status after turning scheduled publishing on = %q, want published", got)
	}
}

func TestScheduledStatusRequiresPublishAt(t *testing.T) {
	pool := testdb.Open(t)
	authorID := testdb.User(t, pool, "administrator")
	store := content.NewStore(pool, &testdb.Notifier{})
	entry, err := store.Create(t.Context(), content.Input{Type: "post", Slug: "schedule-me", Lang: "en", Title: "Schedule", Body: []byte(`[]`)},
		&auth.User{ID: authorID, Role: "administrator"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), entry.ID, "scheduled"); err == nil {
		t.Fatal("scheduled status without publish_at succeeded, want validation error")
	}
}

func TestWorkerPurgesMenuAndTermPages(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	entryID, termID, menuID := uuid.New(), uuid.New(), uuid.New()
	authorID := testdb.User(t, pool, "editor")
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', 'menu-term-`+entryID.String()[:8]+`', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $3, $3)`,
		entryID, uuid.New(), authorID); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', 'en', 'sched-`+termID.String()[:8]+`', 'Tag', $1)`, termID); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entryID, termID); err != nil {
		t.Fatalf("attach term: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO menus (id, location, lang, name) VALUES ($1, 'sched-`+menuID.String()[:8]+`', 'en', 'Menu')`, menuID); err != nil {
		t.Fatalf("insert menu: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO menu_items (id, menu_id, position, label, entry_id) VALUES ($1, $2, 0, 'Due', $3)`,
		uuid.New(), menuID, entryID); err != nil {
		t.Fatalf("insert menu item: %v", err)
	}

	if err := scheduler.NewWorker(pool, &testdb.Notifier{}).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	for _, tag := range []string{"term:" + termID.String(), "site"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pending_publish_tags WHERE tag = $1)`, tag).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Errorf("pending tag %q missing after scheduled publish", tag)
		}
	}
}

func TestScheduledPublishingDoesNotWaitBehindStaticBuilds(t *testing.T) {
	scheduled := scheduler.PublishDueArgs{}.InsertOpts().Queue
	if scheduled != scheduler.Queue {
		t.Fatalf("scheduler job queue = %q, want %q", scheduled, scheduler.Queue)
	}
	if build := (deploy.StaticDeployArgs{}).InsertOpts().Queue; scheduled == build {
		t.Fatalf("scheduler shares queue %q with static builds", build)
	}
}

func scheduledDraftFixture(t *testing.T, pool *pgxpool.Pool, store *content.Store, slug string) content.Entry {
	t.Helper()
	return scheduledDraftChangeFixture(t, pool, store, slug, slug, auth.RoleEditor)
}

func scheduledDraftChangeFixture(t *testing.T, pool *pgxpool.Pool, store *content.Store, slug, draftSlug string, role auth.Role) content.Entry {
	t.Helper()
	ctx := t.Context()
	entryID, group := uuid.New(), uuid.New()
	authorID := testdb.User(t, pool, string(role))
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, published_at, author_id)
		VALUES ($1, 'post', $2, 'en', $3, 'published', 'Live title', now(), $4)`, entryID, slug, group, authorID); err != nil {
		t.Fatalf("insert published entry: %v", err)
	}
	user := &auth.User{ID: authorID, Role: role}
	in := content.Input{Type: "post", Slug: draftSlug, Lang: "en", Title: "Scheduled title", Body: []byte(`[]`), SEO: []byte(`{}`)}
	if _, err := store.Save(ctx, entryID, in, user, content.SaveOptions{IfVersion: 1}); err != nil {
		t.Fatalf("save draft: %v", err)
	}
	scheduled, err := store.ScheduleDraft(ctx, entryID, time.Now().Add(time.Hour), user)
	if err != nil {
		t.Fatalf("schedule draft: %v", err)
	}
	return scheduled
}

func makeDraftDue(t *testing.T, pool *pgxpool.Pool, entryID uuid.UUID) {
	t.Helper()
	makeDraftDueAt(t, pool, entryID, time.Now().Add(-time.Minute))
}

func makeDraftDueAt(t *testing.T, pool *pgxpool.Pool, entryID uuid.UUID, publishAt time.Time) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = $2 WHERE entry_id = $1`, entryID, publishAt); err != nil {
		t.Fatalf("make draft due: %v", err)
	}
}

func TestWorkerAppliesDueDraftChange(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	scheduled := scheduledDraftFixture(t, pool, store, "due-change")

	public, _, _, err := store.GetPublished(t.Context(), "post", "en", "due-change", content.Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	if public.Title != "Live title" {
		t.Fatalf("public title before the scheduled time = %q, want the live title", public.Title)
	}

	makeDraftDue(t, pool, scheduled.ID)
	worker := scheduler.NewWorker(pool, notify)
	if err := worker.Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	public, _, _, err = store.GetPublished(t.Context(), "post", "en", "due-change", content.Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	if public.Title != "Scheduled title" || public.Version != scheduled.Version+1 {
		t.Fatalf("public after the scheduled time = title %q version %d, want Scheduled title at %d", public.Title, public.Version, scheduled.Version+1)
	}
	var drafts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_drafts WHERE entry_id = $1`, scheduled.ID).Scan(&drafts); err != nil || drafts != 0 {
		t.Fatalf("drafts after apply = %d (%v), want 0", drafts, err)
	}
	revisions, err := store.ListRevisions(t.Context(), scheduled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 2 || revisions[0].Title != "Live title" {
		t.Fatalf("revisions = %+v, want the draft save and the replaced live content", revisions)
	}
	if len(notify.Calls()) != 1 {
		t.Fatalf("notifier calls = %d, want 1", len(notify.Calls()))
	}

	if err := worker.Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("second work: %v", err)
	}
	again, err := store.Get(t.Context(), scheduled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Version != scheduled.Version+1 {
		t.Fatalf("version after a second run = %d, want %d", again.Version, scheduled.Version+1)
	}
}

func TestWorkerApplyingSourceDraftFlagsTranslations(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	scheduled := scheduledDraftFixture(t, pool, store, "translated-source")
	if scheduled.AuthorID == nil {
		t.Fatal("fixture entry has no author")
	}
	translationID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, author_id)
		VALUES ($1, 'post', 'translated-target', 'de', $2, 'published', 'Übersetzung', $3)`,
		translationID, scheduled.TranslationGroup, *scheduled.AuthorID); err != nil {
		t.Fatalf("insert translation: %v", err)
	}

	var beforeVersion int
	if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, translationID).Scan(&beforeVersion); err != nil {
		t.Fatalf("read translation version before apply: %v", err)
	}
	makeDraftDue(t, pool, scheduled.ID)
	if err := scheduler.NewWorker(pool, notify).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	var sourceChanged bool
	var version int
	if err := pool.QueryRow(t.Context(), `SELECT source_changed, version FROM entries WHERE id = $1`, translationID).Scan(&sourceChanged, &version); err != nil {
		t.Fatalf("read translation: %v", err)
	}
	if !sourceChanged || version != beforeVersion+1 {
		t.Fatalf("translation after applying the source draft = source_changed %v version %d, want true/%d", sourceChanged, version, beforeVersion+1)
	}
}

func TestWorkerMarksConflictingDraftChangeNeedsReview(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	scheduled := scheduledDraftFixture(t, pool, store, "conflicting-change")
	beforeRevisions, err := store.ListRevisions(t.Context(), scheduled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET version = version + 1 WHERE id = $1`, scheduled.ID); err != nil {
		t.Fatal(err)
	}
	makeDraftDue(t, pool, scheduled.ID)

	if err := scheduler.NewWorker(pool, notify).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	var title string
	var needsReview bool
	var version int
	if err := pool.QueryRow(t.Context(), `SELECT e.title, e.version, d.needs_review
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, scheduled.ID).Scan(&title, &version, &needsReview); err != nil {
		t.Fatalf("read entry and draft: %v", err)
	}
	if title != "Live title" || version != scheduled.Version+1 || !needsReview {
		t.Fatalf("conflicting apply left title %q version %d needs_review %v, want Live title at the directly changed version marked needs_review", title, version, needsReview)
	}
	afterRevisions, err := store.ListRevisions(t.Context(), scheduled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterRevisions) != len(beforeRevisions) {
		t.Fatalf("conflict wrote %d revisions, want %d", len(afterRevisions), len(beforeRevisions))
	}
	if len(notify.Calls()) != 0 {
		t.Fatalf("conflict notified %v, want nothing", notify.Calls())
	}
}

func TestWorkerSkipsPoisonedDraftChangeAndAppliesLaterOne(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	poisoned := scheduledDraftChangeFixture(t, pool, store, "poisoned-live", "poisoned-new", auth.RoleEditor)
	good := scheduledDraftFixture(t, pool, store, "good-live")
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, author_id)
		VALUES ($1, 'post', 'poisoned-new', 'en', $2, 'draft', 'Taken', $3)`,
		uuid.New(), uuid.New(), good.AuthorID); err != nil {
		t.Fatalf("insert conflicting entry: %v", err)
	}
	makeDraftDueAt(t, pool, poisoned.ID, time.Now().Add(-2*time.Minute))
	makeDraftDueAt(t, pool, good.ID, time.Now().Add(-time.Minute))

	if err := scheduler.NewWorker(pool, notify).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	var poisonedTitle, poisonedSlug string
	var needsReview bool
	var reason *string
	if err := pool.QueryRow(t.Context(), `SELECT e.title, e.slug, d.needs_review, d.needs_review_reason
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, poisoned.ID).
		Scan(&poisonedTitle, &poisonedSlug, &needsReview, &reason); err != nil {
		t.Fatalf("read poisoned entry and draft: %v", err)
	}
	if poisonedTitle != "Live title" || poisonedSlug != "poisoned-live" || !needsReview || reason == nil || *reason == "" {
		t.Fatalf("poisoned change left title %q slug %q needs_review %v reason %v, want the live entry unchanged and a review reason", poisonedTitle, poisonedSlug, needsReview, reason)
	}
	public, _, _, err := store.GetPublished(t.Context(), "post", "en", "good-live", content.Fallback{})
	if err != nil {
		t.Fatalf("read good entry: %v", err)
	}
	if public.Title != "Scheduled title" {
		t.Fatalf("good change title = %q, want Scheduled title", public.Title)
	}
}

func TestWorkerMarksScheduledChangeNeedsReviewWhenSchedulerCannotPublish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		removeSQL string
	}{
		{"demoted", `UPDATE users SET role = 'contributor' WHERE id = $1`},
		{"deleted", `DELETE FROM users WHERE id = $1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			notify := &testdb.Notifier{}
			store := content.NewStore(pool, notify)
			scheduled := scheduledDraftChangeFixture(t, pool, store, "unauthorized-live", "unauthorized-live", auth.RoleAuthor)
			if scheduled.AuthorID == nil {
				t.Fatal("fixture entry has no author")
			}
			if _, err := pool.Exec(t.Context(), tc.removeSQL, *scheduled.AuthorID); err != nil {
				t.Fatalf("remove publish right: %v", err)
			}
			makeDraftDue(t, pool, scheduled.ID)

			if err := scheduler.NewWorker(pool, notify).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
				t.Fatalf("work: %v", err)
			}
			var title string
			var needsReview bool
			var reason *string
			if err := pool.QueryRow(t.Context(), `SELECT e.title, d.needs_review, d.needs_review_reason
				FROM entries e JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, scheduled.ID).
				Scan(&title, &needsReview, &reason); err != nil {
				t.Fatalf("read entry and draft: %v", err)
			}
			if title != "Live title" || !needsReview || reason == nil || *reason == "" {
				t.Fatalf("after scheduler lost the right title %q needs_review %v reason %v, want the live entry unchanged with a review reason", title, needsReview, reason)
			}
		})
	}
}

func TestWorkerScheduledSlugMoveKeepsManagedRedirectForAuthor(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	scheduled := scheduledDraftChangeFixture(t, pool, store, "author-live", "redirect-target", auth.RoleAuthor)
	if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status)
		VALUES ($1, '/blog/redirect-target/', '/blog/elsewhere/', 301)`, uuid.New()); err != nil {
		t.Fatalf("insert managed redirect: %v", err)
	}
	makeDraftDue(t, pool, scheduled.ID)

	if err := scheduler.NewWorker(pool, notify).Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	var slug string
	var needsReview bool
	var reason *string
	if err := pool.QueryRow(t.Context(), `SELECT e.slug, d.needs_review, d.needs_review_reason
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, scheduled.ID).
		Scan(&slug, &needsReview, &reason); err != nil {
		t.Fatalf("read entry and draft: %v", err)
	}
	wantReason := "a managed redirect uses this address; ask an editor to remove it first"
	if slug != "author-live" || !needsReview || reason == nil || *reason != wantReason {
		t.Fatalf("author scheduled move left slug %q needs_review %v reason %v, want author-live marked needs_review with reason %q", slug, needsReview, reason, wantReason)
	}
	var redirects int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM redirects WHERE source_path = '/blog/redirect-target/'`).Scan(&redirects); err != nil {
		t.Fatal(err)
	}
	if redirects != 1 {
		t.Fatalf("managed redirects at the target = %d, want 1", redirects)
	}
}

func TestConcurrentScheduledChangeAppliesOnce(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	scheduled := scheduledDraftFixture(t, pool, store, "race-change")
	makeDraftDue(t, pool, scheduled.ID)

	ctx := t.Context()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			errs <- scheduler.NewWorker(pool, notify).Work(ctx, &river.Job[scheduler.PublishDueArgs]{})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent work: %v", err)
		}
	}
	got, err := store.Get(t.Context(), scheduled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Scheduled title" || got.Version != scheduled.Version+1 {
		t.Fatalf("after concurrent runs title/version = %q/%d, want Scheduled title/%d", got.Title, got.Version, scheduled.Version+1)
	}
}

func TestDuePublishWaitsForLanguageMove(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, scheduled_by)
		VALUES ($1, 'post', 'due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $3)`,
		uuid.New(), uuid.New(), testdb.User(t, pool, "editor")); err != nil {
		t.Fatal(err)
	}

	tx := testdb.BeginLanguageWrite(t, pool)
	done := make(chan error, 1)
	go func() {
		done <- scheduler.NewWorker(pool, &testdb.Notifier{}).Work(ctx, &river.Job[scheduler.PublishDueArgs]{})
	}()
	testdb.WaitForLanguageLock(t, pool, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE slug = 'due'`).Scan(&status); err != nil || status != "published" {
		t.Fatalf("status = %q, %v; want published", status, err)
	}
}

func TestScheduledPublishNamesTheEntryWithoutAnActor(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authorID := testdb.User(t, pool, "author")
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', 'named', 'en', $2, 'scheduled', 'Named Post', now() - interval '1 minute', $3, $3)`,
		uuid.New(), uuid.New(), authorID); err != nil {
		t.Fatalf("insert scheduled entry: %v", err)
	}
	if err := scheduler.NewWorker(pool, &testdb.Notifier{}).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("scheduler: %v", err)
	}
	var actor, entryID *uuid.UUID
	var summary string
	if err := pool.QueryRow(ctx, `SELECT actor_id, summary, entry_id FROM pending_publish_changes`).Scan(&actor, &summary, &entryID); err != nil {
		t.Fatalf("read pending change: %v", err)
	}
	if actor != nil || summary != "Published 'Named Post'" {
		t.Fatalf("pending change = actor %v, summary %q; want no actor and the entry named", actor, summary)
	}
	if entryID == nil {
		t.Fatal("the scheduled publish did not keep its entry id")
	}
}
