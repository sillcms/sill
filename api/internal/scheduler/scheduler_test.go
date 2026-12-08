package scheduler_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

type tagRecorder struct{}

func (tagRecorder) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	return deploy.RecordTagsTx(ctx, tx, tags)
}

func TestWorkerPublishesOnlyDueEntries(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	dueID, futureID := uuid.New(), uuid.New()
	dueGroup, futureGroup := uuid.New(), uuid.New()
	authorID := testdb.User(t, pool, "author")
	_, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id)
		VALUES ($1, 'post', 'due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $5),
		       ($3, 'post', 'future', 'en', $4, 'scheduled', 'Future', now() + interval '1 hour', $5)`,
		dueID, dueGroup, futureID, futureGroup, authorID)
	if err != nil {
		t.Fatalf("insert scheduled entries: %v", err)
	}

	store := content.NewStore(pool, tagRecorder{})
	if entries, err := store.ListPublished(ctx, "en", "post"); err != nil || len(entries) != 0 {
		t.Fatalf("scheduled ListPublished len/error = %d/%v, want 0/nil", len(entries), err)
	}
	if _, _, _, err := store.GetPublished(ctx, "post", "en", "due"); err != content.ErrNotFound {
		t.Fatalf("scheduled GetPublished error = %v, want ErrNotFound", err)
	}

	worker := scheduler.NewWorker(pool, tagRecorder{})
	job := &river.Job[scheduler.PublishDueArgs]{Args: scheduler.PublishDueArgs{}}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("second run: %v", err)
	}

	var dueStatus, futureStatus string
	var duePublishedAt, duePublishAt time.Time
	if err := pool.QueryRow(ctx, `SELECT status, published_at, publish_at FROM entries WHERE id = $1`, dueID).
		Scan(&dueStatus, &duePublishedAt, &duePublishAt); err != nil {
		t.Fatalf("read due entry: %v", err)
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

func TestScheduledStatusRequiresPublishAt(t *testing.T) {
	pool := testdb.Open(t)
	authorID := testdb.User(t, pool, "administrator")
	store := content.NewStore(pool, tagRecorder{})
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
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id)
		VALUES ($1, 'post', 'menu-term-`+entryID.String()[:8]+`', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $3)`,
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

	if err := scheduler.NewWorker(pool, tagRecorder{}).Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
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
