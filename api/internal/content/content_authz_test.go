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
				err = store.Delete(ctx, draft.ID, contributor)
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
