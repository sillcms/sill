package content

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func newTestUser(t *testing.T, pool *pgxpool.Pool, role auth.Role) *auth.User {
	t.Helper()
	u := &auth.User{ID: uuid.New(), Role: role}
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Test', $3)`,
		u.ID, u.ID.String()+"@example.test", string(role)); err != nil {
		t.Fatalf("create %s: %v", role, err)
	}
	return u
}

// The handler authorises on a read outside the write transaction, so an editor
// can publish between that check and the write; the store must re-check.
func TestContributorWriteAfterEditorPublishIsRefused(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := context.Background()
	contributor := newTestUser(t, pool, auth.RoleContributor)

	for _, op := range []string{"update", "delete"} {
		t.Run(op, func(t *testing.T) {
			draft, err := store.Create(ctx, Input{Type: "post", Slug: "race-" + token(), Lang: "en", Title: "Draft"}, contributor)
			if err != nil {
				t.Fatalf("create draft: %v", err)
			}
			current, err := store.Get(ctx, draft.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !auth.CanEditEntry(contributor, current.AuthorID, current.Status) {
				t.Fatal("contributor should pass the handler check on their own draft")
			}
			if _, err := store.SetStatus(ctx, draft.ID, "published"); err != nil {
				t.Fatalf("editor publish: %v", err)
			}
			calls := len(notify.Calls())

			if op == "update" {
				_, err = store.Update(ctx, draft.ID, Input{Type: "post", Slug: draft.Slug, Lang: "en", Title: "changed by C"}, contributor)
			} else {
				_, err = store.Delete(ctx, draft.ID, contributor)
			}
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("%s after publish error = %v, want ErrForbidden", op, err)
			}
			after, err := store.Get(ctx, draft.ID)
			if err != nil {
				t.Fatalf("entry gone after refused %s: %v", op, err)
			}
			if after.Title != "Draft" || after.Status != "published" {
				t.Fatalf("entry changed: title %q status %q", after.Title, after.Status)
			}
			if len(notify.Calls()) != calls {
				t.Fatalf("refused %s queued a deploy", op)
			}
		})
	}
}

func TestContributorRestoreAfterEditorPublishIsRefused(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	contributor := newTestUser(t, pool, auth.RoleContributor)

	draft, err := store.Create(ctx, Input{Type: "post", Slug: "race-restore-" + token(), Lang: "en", Title: "One"}, contributor)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := store.Update(ctx, draft.ID, Input{Type: "post", Slug: draft.Slug, Lang: "en", Title: "Two"}, contributor); err != nil {
		t.Fatalf("contributor edit of own draft: %v", err)
	}
	revs, err := store.ListRevisions(ctx, draft.ID)
	if err != nil || len(revs) == 0 {
		t.Fatalf("revisions: %v (%d)", err, len(revs))
	}
	if _, err := store.SetStatus(ctx, draft.ID, "published"); err != nil {
		t.Fatalf("editor publish: %v", err)
	}
	if _, err := store.RestoreRevision(ctx, draft.ID, revs[0].ID, contributor); !errors.Is(err, ErrForbidden) {
		t.Fatalf("restore after publish error = %v, want ErrForbidden", err)
	}
}

// A scheduled entry goes live without another check, so a save that waits for
// the row is decided by the status it finds there, not by the one it read before.
func TestSaveDuringSchedulingByAnEditorIsRefused(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := context.Background()
	author := newTestUser(t, pool, auth.RoleAuthor)
	author.PublishingWithdrawn = true
	draft, err := store.Create(ctx, Input{Type: "post", Slug: "sched-race-" + token(), Lang: "en", Title: "Reviewed"}, author)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(notify.Calls())

	err = testdb.ChangeDuring(t, pool, func() error {
		_, err := store.Update(ctx, draft.ID, Input{Type: "post", Slug: draft.Slug, Lang: "en", Title: "Swapped"}, author)
		return err
	}, `UPDATE entries SET status = 'scheduled', publish_at = now() + interval '1 hour' WHERE id = $1`, draft.ID)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("save during the scheduling = %v, want ErrForbidden", err)
	}
	after, err := store.Get(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Title != "Reviewed" || after.Version != draft.Version {
		t.Errorf("entry after the refused save = %q version %d, want it unchanged", after.Title, after.Version)
	}
	if len(notify.Calls()) != calls {
		t.Error("the refused save queued a deploy")
	}
}
