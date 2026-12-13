package content

import (
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

// The handler authorises on a read outside the transaction, so an editor can
// publish between that check and the write; the store must re-check the caller.
func TestContributorAssignmentAfterEditorPublishIsRefused(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	contributor := newTestUser(t, pool, auth.RoleContributor)

	draft, err := store.Create(ctx, Input{Type: "post", Slug: "assign-race-" + token(), Lang: "en", Title: "Draft"}, contributor)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := store.Assign(ctx, draft.ID, AssignmentInput{EditorID: &contributor.ID}, contributor); err != nil {
		t.Fatalf("contributor assigns own draft: %v", err)
	}
	if _, err := store.SetStatus(ctx, draft.ID, "published"); err != nil {
		t.Fatalf("editor publish: %v", err)
	}

	if _, err := store.Assign(ctx, draft.ID, AssignmentInput{}, contributor); !errors.Is(err, ErrForbidden) {
		t.Fatalf("assign after publish error = %v, want ErrForbidden", err)
	}
	if _, err := store.Unassign(ctx, draft.ID, contributor.ID, contributor); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unassign after publish error = %v, want ErrForbidden", err)
	}
	var editorStillSet bool
	if err := pool.QueryRow(ctx, `SELECT editor_id = $2 FROM entry_assignments WHERE entry_id = $1`, draft.ID, contributor.ID).Scan(&editorStillSet); err != nil || !editorStillSet {
		t.Fatalf("assignment changed by a refused write (editor set %v, err %v)", editorStillSet, err)
	}
}
