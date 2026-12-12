package httpapi

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

// entryAs reads the admin entry detail with token.
func (f reviewFixture) entryAs(t *testing.T, id uuid.UUID, token string) content.Entry {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/entries/"+id.String(), token, nil)
	if status != http.StatusOK {
		t.Fatalf("get entry: %d %s", status, raw)
	}
	return decodeData[content.Entry](t, raw)
}

func boolKey(b *bool) string {
	switch {
	case b == nil:
		return "absent"
	case *b:
		return "true"
	}
	return "false"
}

func TestEntryDetailReviewFlags(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)

	// Check 4: a draft has no round, so nobody may decide or withdraw it.
	got := f.entryAs(t, e.ID, f.editor)
	if boolKey(got.CanDecideReview) != "false" || boolKey(got.CanWithdrawReview) != "false" || got.ReviewSubmittedBy != nil {
		t.Fatalf("draft detail: decide %s withdraw %s submitted_by %v, want false false absent",
			boolKey(got.CanDecideReview), boolKey(got.CanWithdrawReview), got.ReviewSubmittedBy)
	}

	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}

	// Check 1: the assigned editor.
	got = f.entryAs(t, e.ID, f.editor)
	if got.ReviewerID == nil || *got.ReviewerID != f.editorID || got.ReviewerName == nil || *got.ReviewerName != "Eve Editor" {
		t.Errorf("reviewer = %v %v, want %s Eve Editor", got.ReviewerID, got.ReviewerName, f.editorID)
	}
	if got.ReviewSubmittedBy == nil || *got.ReviewSubmittedBy != f.authorID {
		t.Errorf("review_submitted_by = %v, want %s", got.ReviewSubmittedBy, f.authorID)
	}
	if boolKey(got.CanDecideReview) != "true" || boolKey(got.CanWithdrawReview) != "true" {
		t.Errorf("reviewer flags: decide %s withdraw %s, want true true", boolKey(got.CanDecideReview), boolKey(got.CanWithdrawReview))
	}

	// Check 2: the submitter.
	got = f.entryAs(t, e.ID, f.author)
	if boolKey(got.CanDecideReview) != "false" || boolKey(got.CanWithdrawReview) != "true" {
		t.Errorf("submitter flags: decide %s withdraw %s, want false true", boolKey(got.CanDecideReview), boolKey(got.CanWithdrawReview))
	}

	// Check 3: a contributor reads their own post an editor sent for review.
	own := f.draftPost(t, f.contributor)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, ""), f.editor, map[string]any{}); status != http.StatusOK {
		t.Fatalf("editor submits contributor post: %d %s", status, raw)
	}
	got = f.entryAs(t, own.ID, f.contributor)
	if boolKey(got.CanDecideReview) != "false" || boolKey(got.CanWithdrawReview) != "false" {
		t.Errorf("contributor flags: decide %s withdraw %s, want false false", boolKey(got.CanDecideReview), boolKey(got.CanWithdrawReview))
	}
	approve := map[string]any{"expected_version": got.Version}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, "/approve"), f.contributor, approve); status != http.StatusForbidden {
		t.Errorf("contributor approve: %d %s, want 403", status, raw)
	}

	// Changes requested: the round is open but waits on the submitter.
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.editor, map[string]any{"note": "Fix it"}); status != http.StatusOK {
		t.Fatalf("request changes: %d %s", status, raw)
	}
	got = f.entryAs(t, e.ID, f.editor)
	if boolKey(got.CanDecideReview) != "false" || boolKey(got.CanWithdrawReview) != "true" {
		t.Errorf("changes requested flags: decide %s withdraw %s, want false true", boolKey(got.CanDecideReview), boolKey(got.CanWithdrawReview))
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": got.Version}); status != http.StatusConflict {
		t.Errorf("approve after changes requested: %d %s, want 409", status, raw)
	}
}

// TestCanDecideReviewMatchesApprove covers each case of decideReview's rule
// and checks the detail flag against what approve does.
func TestCanDecideReviewMatchesApprove(t *testing.T) {
	f := newReviewFixture(t)
	_, otherEditor := userToken(t, f.pool, "editor")
	for _, tc := range []struct {
		name   string
		submit map[string]any
		token  string
		want   bool
	}{
		{"assigned reviewer", map[string]any{"reviewer_id": f.editorID}, f.editor, true},
		{"edit_any with no reviewer", map[string]any{}, otherEditor, true},
		{"submitter", map[string]any{}, f.author, false},
		{"other user with a reviewer assigned", map[string]any{"reviewer_id": f.editorID}, otherEditor, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := f.draftPost(t, f.author)
			if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, tc.submit); status != http.StatusOK {
				t.Fatalf("submit: %d %s", status, raw)
			}
			got := f.entryAs(t, e.ID, tc.token)
			if got.CanDecideReview == nil {
				t.Fatal("can_decide_review absent")
			}
			status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), tc.token, map[string]any{"expected_version": got.Version})
			approved := status == http.StatusOK
			if *got.CanDecideReview != tc.want || approved != tc.want {
				t.Errorf("can_decide_review %v, approve %d %s; want both %v", *got.CanDecideReview, status, raw, tc.want)
			}
		})
	}
}
