package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/content"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type gateFixture struct {
	reviewFixture
	adminID uuid.UUID
	admin   string
}

func newGateFixture(t *testing.T) gateFixture {
	t.Helper()
	f := gateFixture{reviewFixture: newReviewFixture(t)}
	f.adminID, f.admin = userToken(t, f.pool, "administrator")
	return f
}

// requireApproval sets the site setting, and turns it off again when the test
// ends: the package's tests share one database.
func (f gateFixture) requireApproval(t *testing.T, on bool) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`); err != nil {
			t.Error(err)
		}
	})
	status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/settings", f.admin, map[string]any{"require_approval": on})
	if status != http.StatusOK || !strings.Contains(string(raw), `"require_approval":`+strconv.FormatBool(on)) {
		t.Fatalf("set require_approval %v: %d %s", on, status, raw)
	}
}

func (f gateFixture) setStatus(t *testing.T, id uuid.UUID, token string, body map[string]any) (int, []byte) {
	t.Helper()
	return apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token, body)
}

func (f gateFixture) version(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var v int
	if err := f.pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// submitAndApprove sends the entry for review by the author with the editor
// as reviewer, and has the editor approve its current version.
func (f gateFixture) submitAndApprove(t *testing.T, id uuid.UUID) {
	t.Helper()
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(id, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(id, "/approve"), f.editor,
		map[string]any{"expected_version": f.version(t, id)}); status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, raw)
	}
}

// livePost creates the author's post and has the editor publish it while the
// gate is off.
func (f gateFixture) livePost(t *testing.T) content.Entry {
	t.Helper()
	e := f.draftPost(t, f.author)
	if status, raw := f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
	return e
}

func (f gateFixture) saveTitle(t *testing.T, e content.Entry, token, title string) {
	t.Helper()
	if status, raw := putEntry(t, f.app, f.pool, e.ID, token, map[string]any{"type": "post", "slug": e.Slug, "lang": "en", "title": title}); status != http.StatusOK {
		t.Fatalf("save %q: %d %s", title, status, raw)
	}
}

func (f gateFixture) liveTitle(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var title string
	if err := f.pool.QueryRow(t.Context(), `SELECT title FROM entries WHERE id = $1`, id).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

func wantApprovalRequired(t *testing.T, what string, status int, raw []byte) {
	t.Helper()
	if status != http.StatusConflict || !strings.Contains(string(raw), `"code":"approval_required"`) {
		t.Fatalf("%s: %d %s, want 409 approval_required", what, status, raw)
	}
}

func runScheduler(t *testing.T, f gateFixture) {
	t.Helper()
	worker := scheduler.NewWorker(f.pool, &testdb.Notifier{})
	if err := worker.Work(t.Context(), &river.Job[scheduler.PublishDueArgs]{Args: scheduler.PublishDueArgs{}}); err != nil {
		t.Fatal(err)
	}
}

// Acceptance checks 1, 2, 3, 5 and 8 of https://github.com/sillcms/sill/issues/364.
func TestApprovalGatePublishStatus(t *testing.T) {
	f := newGateFixture(t)

	// Check 1.
	status, raw := apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/settings", f.admin, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"require_approval":false`) {
		t.Fatalf("fresh settings: %d %s, want require_approval false", status, raw)
	}
	f.livePost(t)

	// Check 2.
	f.requireApproval(t, true)
	e := f.draftPost(t, f.author)
	status, raw = f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish unapproved", status, raw)
	if got := f.entry(t, e.ID); got.Status != "draft" {
		t.Fatalf("after refused publish status = %q, want draft", got.Status)
	}
	status, raw = f.setStatus(t, e.ID, f.editor, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)})
	wantApprovalRequired(t, "schedule unapproved", status, raw)

	// Check 3.
	f.submitAndApprove(t, e.ID)
	if status, raw = f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish approved: %d %s", status, raw)
	}

	// Check 5.
	unapproved := f.draftPost(t, f.author)
	override := map[string]any{"status": "published", "override_approval": true}
	if status, raw = f.setStatus(t, unapproved.ID, f.editor, override); status != http.StatusForbidden {
		t.Fatalf("editor override: %d %s, want 403", status, raw)
	}
	if status, raw = f.setStatus(t, unapproved.ID, f.admin, override); status != http.StatusOK {
		t.Fatalf("administrator override: %d %s", status, raw)
	}
	var overriddenBy *uuid.UUID
	var overriddenAt *time.Time
	if err := f.pool.QueryRow(t.Context(), `SELECT overridden_by, overridden_at FROM entry_reviews WHERE entry_id = $1`, unapproved.ID).
		Scan(&overriddenBy, &overriddenAt); err != nil {
		t.Fatal(err)
	}
	if overriddenBy == nil || *overriddenBy != f.adminID || overriddenAt == nil {
		t.Fatalf("overridden_by %v at %v, want the administrator", overriddenBy, overriddenAt)
	}

	// Check 8.
	again := f.draftPost(t, f.author)
	status, raw = f.setStatus(t, again.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish unapproved before turning the gate off", status, raw)
	f.requireApproval(t, false)
	if status, raw = f.setStatus(t, again.ID, f.editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish with the gate off: %d %s", status, raw)
	}
}

// A settings save that leaves require_approval out keeps it on.
func TestRequireApprovalKeptWhenOmitted(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/settings", f.admin, map[string]any{"timezone": "UTC"})
	if status != http.StatusOK || !strings.Contains(string(raw), `"require_approval":true`) {
		t.Fatalf("save without require_approval: %d %s, want it still true", status, raw)
	}
}

// Acceptance check 4.
func TestApprovalGateDraftPublish(t *testing.T) {
	f := newGateFixture(t)
	e := f.livePost(t)
	f.requireApproval(t, true)
	f.saveTitle(t, e, f.author, "Approved change")
	f.submitAndApprove(t, e.ID)
	f.saveTitle(t, e, f.author, "One more change")

	resp := draftRequest(t, f.app, http.MethodPost, e.ID, "/draft/publish", f.editor, f.version(t, e.ID))
	wantApprovalRequired(t, "publish draft changed after approval", resp.status, resp.body)
	if got := f.liveTitle(t, e.ID); got != "Under review" {
		t.Fatalf("live title = %q, want it unchanged", got)
	}
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/draft/schedule", f.editor,
		map[string]any{"publish_at": time.Now().Add(time.Hour)})
	wantApprovalRequired(t, "schedule draft changed after approval", status, raw)
}

func (f gateFixture) scheduleDraftDue(t *testing.T, id uuid.UUID) {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/draft/schedule", f.editor,
		map[string]any{"publish_at": time.Now().Add(time.Hour)})
	if status != http.StatusOK {
		t.Fatalf("schedule draft: %d %s", status, raw)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func (f gateFixture) draftNeedsReview(t *testing.T, id uuid.UUID) (bool, *string) {
	t.Helper()
	var needsReview bool
	var reason *string
	if err := f.pool.QueryRow(t.Context(), `SELECT needs_review, needs_review_reason FROM entry_drafts WHERE entry_id = $1`, id).
		Scan(&needsReview, &reason); err != nil {
		t.Fatal(err)
	}
	return needsReview, reason
}

// Acceptance check 6, and that scheduling an approved draft keeps its approval.
func TestApprovalGateScheduledDraft(t *testing.T) {
	f := newGateFixture(t)
	applied, edited := f.livePost(t), f.livePost(t)
	f.requireApproval(t, true)

	f.saveTitle(t, applied, f.author, "Approved and scheduled")
	f.submitAndApprove(t, applied.ID)
	f.scheduleDraftDue(t, applied.ID)

	f.saveTitle(t, edited, f.author, "Approved change")
	f.submitAndApprove(t, edited.ID)
	f.scheduleDraftDue(t, edited.ID)
	f.saveTitle(t, edited, f.author, "Edited after approval")

	runScheduler(t, f)
	if got := f.liveTitle(t, applied.ID); got != "Approved and scheduled" {
		t.Fatalf("approved scheduled draft: live title = %q, want it applied", got)
	}
	if got := f.liveTitle(t, edited.ID); got != "Under review" {
		t.Fatalf("draft edited after approval: live title = %q, want it unchanged", got)
	}
	if needsReview, reason := f.draftNeedsReview(t, edited.ID); !needsReview || reason == nil || *reason != "approval required" {
		t.Fatalf("needs_review %v reason %v, want true \"approval required\"", needsReview, reason)
	}
}

// A due scheduled entry without a current approval stays scheduled.
func TestApprovalGateScheduledEntry(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	approved, unapproved := f.draftPost(t, f.author), f.draftPost(t, f.author)
	f.submitAndApprove(t, approved.ID)
	if status, raw := f.setStatus(t, approved.ID, f.editor, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)}); status != http.StatusOK {
		t.Fatalf("schedule approved: %d %s", status, raw)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET status = 'scheduled', publish_at = now() - interval '1 minute'
		WHERE id = ANY($1)`, []uuid.UUID{approved.ID, unapproved.ID}); err != nil {
		t.Fatal(err)
	}
	runScheduler(t, f)
	if got := f.entry(t, approved.ID).Status; got != "published" {
		t.Fatalf("approved scheduled entry status = %q, want published", got)
	}
	if got := f.entry(t, unapproved.ID).Status; got != "scheduled" {
		t.Fatalf("unapproved scheduled entry status = %q, want scheduled", got)
	}
}

// Whoever saved the entry since it last went live may not decide its review,
// even after the round is withdrawn and resubmitted.
func TestEditorsMayNotApproveTheirChanges(t *testing.T) {
	f := newGateFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	f.saveTitle(t, e, f.editor, "Reviewer's own edit")
	approve := func() int {
		status, _, _ := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": f.version(t, e.ID)})
		return status
	}
	if got := approve(); got != http.StatusForbidden {
		t.Fatalf("reviewer approves own edit: %d, want 403", got)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.editor, map[string]any{"note": "x"}); status != http.StatusForbidden {
		t.Fatalf("reviewer requests changes on own edit: %d %s, want 403", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodDelete, reviewPath(e.ID, ""), f.author, nil); status != http.StatusOK {
		t.Fatalf("withdraw: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("resubmit: %d %s", status, raw)
	}
	if got := approve(); got != http.StatusForbidden {
		t.Fatalf("reviewer approves own edit after resubmit: %d, want 403", got)
	}

	if status, raw := f.setStatus(t, e.ID, f.admin, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
	f.saveTitle(t, e, f.author, "Next change")
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("new round: %d %s", status, raw)
	}
	if got := approve(); got != http.StatusOK {
		t.Fatalf("reviewer approves a round they did not edit: %d, want 200", got)
	}
}

func (f gateFixture) tag(t *testing.T) terms.Term {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms", f.editor,
		map[string]any{"taxonomy": "tag", "lang": "en", "slug": "gate-" + uuid.NewString()[:8], "name": "Gate tag"})
	if status != http.StatusCreated {
		t.Fatalf("create tag: %d %s", status, raw)
	}
	return decodeData[terms.Term](t, raw)
}

func (f gateFixture) setTerms(t *testing.T, id uuid.UUID, token string, ids ...uuid.UUID) {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/entries/"+id.String()+"/terms", token,
		map[string]any{"term_ids": append([]uuid.UUID{}, ids...)})
	if status != http.StatusOK {
		t.Fatalf("set terms: %d %s", status, raw)
	}
}

// An approval covers the entry's terms: a term change puts it out of date
// without bumping the entry's version, and counts the changer as an editor.
func TestTermChangeOutdatesApproval(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	e := f.draftPost(t, f.author)
	f.submitAndApprove(t, e.ID)
	version := f.version(t, e.ID)
	f.setTerms(t, e.ID, f.author, f.tag(t).ID)

	if got := f.entry(t, e.ID).ReviewState; got != content.ReviewApprovalOutdated {
		t.Fatalf("review_state after term change = %q, want approval_outdated", got)
	}
	status, raw := f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish after term change", status, raw)
	if got := f.version(t, e.ID); got != version {
		t.Fatalf("version after term change = %d, want %d", got, version)
	}
	// The editor's next save with the version they read is not stale.
	f.saveTitle(t, e, f.author, "Saved after the term change")

	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("resubmit: %d %s", status, raw)
	}
	f.setTerms(t, e.ID, f.editor)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor,
		map[string]any{"expected_version": f.version(t, e.ID)}); status != http.StatusForbidden {
		t.Fatalf("reviewer approves after changing the terms: %d %s, want 403", status, raw)
	}
}

// A scheduled draft whose entry's terms changed after the approval still
// reaches the gate, which refuses it.
func TestTermChangeStopsApprovedScheduledDraft(t *testing.T) {
	f := newGateFixture(t)
	e := f.livePost(t)
	f.requireApproval(t, true)
	f.saveTitle(t, e, f.author, "Approved change")
	f.submitAndApprove(t, e.ID)
	f.scheduleDraftDue(t, e.ID)
	f.setTerms(t, e.ID, f.author, f.tag(t).ID)

	runScheduler(t, f)
	if got := f.liveTitle(t, e.ID); got != "Under review" {
		t.Fatalf("live title = %q, want it unchanged", got)
	}
	if needsReview, reason := f.draftNeedsReview(t, e.ID); !needsReview || reason == nil || *reason != "approval required" {
		t.Fatalf("needs_review %v reason %v, want true \"approval required\"", needsReview, reason)
	}
}

// Reassigning the reviewer drops an approval already given.
func TestReassigningReviewerDropsApproval(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	otherID, _ := userToken(t, f.pool, "editor")
	e := f.draftPost(t, f.author)
	f.submitAndApprove(t, e.ID)
	if status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/entries/"+e.ID.String()+"/assignees", f.editor,
		map[string]any{"reviewer_id": otherID}); status != http.StatusOK {
		t.Fatalf("reassign: %d %s", status, raw)
	}
	if got := f.entry(t, e.ID).ReviewState; got != content.ReviewDraft {
		t.Fatalf("review_state after reassign = %q, want draft", got)
	}
	status, raw := f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish after reassign", status, raw)
}
