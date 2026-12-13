package scheduler_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

func TestWorkerRecordsSchedulerAsPublisher(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	id := uuid.New()
	scheduledBy := testdb.User(t, pool, "editor")
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, scheduled_by)
		VALUES ($1, 'post', 'audit-due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $3)`,
		id, uuid.New(), scheduledBy); err != nil {
		t.Fatal(err)
	}
	worker := scheduler.NewWorker(pool, &testdb.Notifier{})
	if err := worker.Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatal(err)
	}
	var publishedBy *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT published_by FROM entries WHERE id = $1`, id).Scan(&publishedBy); err != nil {
		t.Fatal(err)
	}
	if publishedBy == nil || *publishedBy != scheduledBy {
		t.Fatalf("published_by = %v, want %s", publishedBy, scheduledBy)
	}
}
