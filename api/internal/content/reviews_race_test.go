package content_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

// TestReviewDecisionWaitsForConcurrentChange pins the row locks a decision
// takes. Another transaction holds the row it changes; the approval must wait
// for it and then see the change, not decide on what it read before.
func TestReviewDecisionWaitsForConcurrentChange(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	reviewer := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	for _, c := range []struct {
		name string
		// change runs in the other transaction, holding its row until commit.
		change func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
		want   func(error) bool
	}{
		{"withdraw", func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
			_, err := tx.Exec(ctx, `UPDATE entry_reviews SET state = 'draft' WHERE entry_id = $1`, id)
			return err
		}, func(err error) bool { return errors.Is(err, content.ErrNotInReview) }},
		{"request changes", func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
			_, err := tx.Exec(ctx, `UPDATE entry_reviews SET state = 'changes_requested', note = 'x' WHERE entry_id = $1`, id)
			return err
		}, func(err error) bool { return errors.Is(err, content.ErrNotInReview) }},
		{"save", func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
			_, err := tx.Exec(ctx, `UPDATE entries SET version = version + 1 WHERE id = $1`, id)
			return err
		}, func(err error) bool {
			var stale content.StaleVersionError
			return errors.As(err, &stale)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			id := uuid.New()
			if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, author_id)
				VALUES ($1, 'post', $2, 'en', gen_random_uuid(), 'draft', 'Race', $3)`, id, "race-"+id.String()[:8], author.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.SubmitForReview(ctx, id, content.ReviewInput{ReviewerID: &reviewer.ID}, author); err != nil {
				t.Fatal(err)
			}
			var version int
			if err := pool.QueryRow(ctx, `SELECT version FROM entries WHERE id = $1`, id).Scan(&version); err != nil {
				t.Fatal(err)
			}

			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if err := c.change(ctx, tx, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := store.ApproveReview(ctx, id, version, new(int), reviewer)
				done <- err
			}()
			select {
			case err := <-done:
				t.Fatalf("approve finished while the %s was uncommitted: %v", c.name, err)
			case <-time.After(300 * time.Millisecond):
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if !c.want(err) {
					t.Fatalf("approve after %s: %v", c.name, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("approve still waiting after commit")
			}
		})
	}
}
