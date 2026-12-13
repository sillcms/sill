package scheduler_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

// TestWorkerEndsReviewRoundsItPublishes pins that scheduled publication ends a
// review round like every other publish path: an entry in review or approved
// goes back to draft, recorded as reset by whoever scheduled it.
func TestWorkerEndsReviewRoundsItPublishes(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authorID := testdb.User(t, pool, "author")
	schedulerID := testdb.User(t, pool, "editor")
	inReview, approved := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', $3, 'en', gen_random_uuid(), 'scheduled', 'In review', now() - interval '1 minute', $5, $6),
		       ($2, 'post', $4, 'en', gen_random_uuid(), 'scheduled', 'Approved', now() - interval '1 minute', $5, $6)`,
		inReview, approved, "review-"+inReview.String()[:8], "review-"+approved.String()[:8], authorID, schedulerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entry_reviews (entry_id, state, submitted_by, submitted_at, approved_version, note)
		VALUES ($1, 'in_review', $3, now(), NULL, 'please look'),
		       ($2, 'approved', $3, now(), (SELECT version FROM entries WHERE id = $2), '')`, inReview, approved, authorID); err != nil {
		t.Fatal(err)
	}

	worker := scheduler.NewWorker(pool, &testdb.Notifier{})
	if err := worker.Work(ctx, &river.Job[scheduler.PublishDueArgs]{Args: scheduler.PublishDueArgs{}}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []uuid.UUID{inReview, approved} {
		var status, state, note string
		var resetBy *uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT e.status, r.state, r.note, r.reset_by
			FROM entries e JOIN entry_reviews r ON r.entry_id = e.id WHERE e.id = $1`, id).
			Scan(&status, &state, &note, &resetBy); err != nil {
			t.Fatal(err)
		}
		if status != "published" || state != "draft" || note != "" || resetBy == nil || *resetBy != schedulerID {
			t.Fatalf("entry %s status/state/note/reset_by = %q/%q/%q/%v, want published/draft/\"\"/%s",
				id, status, state, note, resetBy, schedulerID)
		}
	}
}
