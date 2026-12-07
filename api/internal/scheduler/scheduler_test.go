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
	_, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at)
		VALUES ($1, 'post', 'due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute'),
		       ($3, 'post', 'future', 'en', $4, 'scheduled', 'Future', now() + interval '1 hour')`,
		dueID, dueGroup, futureID, futureGroup)
	if err != nil {
		t.Fatalf("insert scheduled entries: %v", err)
	}

	store := content.NewStore(pool, tagRecorder{})
	if entries, err := store.ListPublished(ctx, "en", "post"); err != nil || len(entries) != 0 {
		t.Fatalf("scheduled ListPublished len/error = %d/%v, want 0/nil", len(entries), err)
	}
	if _, _, err := store.GetPublished(ctx, "post", "en", "due"); err != content.ErrNotFound {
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
