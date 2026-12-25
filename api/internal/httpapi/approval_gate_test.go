package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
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
	f.adminID, f.admin = f.person(t, auth.RoleAdministrator)
	return f
}

func (f gateFixture) publishDraftAs(t *testing.T, id uuid.UUID, token string, session bool, body any) (int, []byte) {
	t.Helper()
	path := "/api/v1/admin/entries/" + id.String() + "/draft/publish"
	header := http.Header{"If-Match": {strconv.Quote(strconv.Itoa(f.version(t, id)))}}
	if session {
		return f.sessionCall(t, http.MethodPost, path, token, body, header)
	}
	status, raw, _ := apiRequestHeader(t, f.app, http.MethodPost, path, token, body, header)
	return status, raw
}

func (f gateFixture) overriddenBy(t *testing.T, id uuid.UUID) *uuid.UUID {
	t.Helper()
	var by *uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT (SELECT overridden_by FROM entry_reviews WHERE entry_id = $1)`, id).Scan(&by); err != nil {
		t.Fatal(err)
	}
	return by
}

func (f gateFixture) updatedBy(t *testing.T, id uuid.UUID) *uuid.UUID {
	t.Helper()
	var by *uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT updated_by FROM entries WHERE id = $1`, id).Scan(&by); err != nil {
		t.Fatal(err)
	}
	return by
}

func (f gateFixture) bulk(t *testing.T, body map[string]any) []content.BulkResult {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/bulk", f.editor, body)
	if status != http.StatusOK {
		t.Fatalf("bulk %v: %d %s", body["action"], status, raw)
	}
	var out struct {
		Results []content.BulkResult `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Results
}

func (f gateFixture) editorCount(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_review_editors WHERE entry_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// requireApproval sets the site setting, and turns it off again when the test
// ends: the package's tests share one database. It sends the administrator's
// session, since only a session may turn the setting off.
func (f gateFixture) requireApproval(t *testing.T, on bool) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`); err != nil {
			t.Error(err)
		}
	})
	status, raw := f.sessionCall(t, http.MethodPut, "/api/v1/admin/settings", f.admin, map[string]any{"require_approval": on}, nil)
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
	// The override is for a person at the admin: an administrator's token,
	// which an agent could hold, may not use it.
	if status, raw = f.setStatus(t, unapproved.ID, f.admin, override); status != http.StatusForbidden {
		t.Fatalf("administrator token override: %d %s, want 403", status, raw)
	}
	if got := f.entry(t, unapproved.ID).Status; got != "draft" {
		t.Fatalf("after token override status = %q, want draft", got)
	}
	statusPath := "/api/v1/admin/entries/" + unapproved.ID.String() + "/status"
	if status, raw = f.sessionCall(t, http.MethodPost, statusPath, f.admin, override, nil); status != http.StatusOK {
		t.Fatalf("administrator session override: %d %s", status, raw)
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

// A due entry its scheduler may publish stays scheduled without a current approval.
func TestApprovalGateScheduledEntry(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	approved, unapproved := f.draftPost(t, f.author), f.draftPost(t, f.author)
	f.submitAndApprove(t, approved.ID)
	if status, raw := f.setStatus(t, approved.ID, f.editor, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)}); status != http.StatusOK {
		t.Fatalf("schedule approved: %d %s", status, raw)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET status = 'scheduled', publish_at = now() - interval '1 minute',
		scheduled_by = $2 WHERE id = ANY($1)`, []uuid.UUID{approved.ID, unapproved.ID}, f.editorID); err != nil {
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
	// The editor's next save with the version they read before the term
	// change is not stale.
	if status, raw, _ := apiRequestHeader(t, f.app, http.MethodPut, "/api/v1/admin/entries/"+e.ID.String(), f.author,
		map[string]any{"type": "post", "slug": e.Slug, "lang": "en", "title": "Saved after the term change"},
		http.Header{"If-Match": {strconv.Quote(strconv.Itoa(version))}}); status != http.StatusOK {
		t.Fatalf("save with the version read before the term change: %d %s", status, raw)
	}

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

// An administrator's session may override the gate on a working draft that
// changed after its approval; a token may not.
func TestApprovalGateDraftPublishOverride(t *testing.T) {
	f := newGateFixture(t)
	e := f.livePost(t)
	f.requireApproval(t, true)
	f.saveTitle(t, e, f.author, "Approved change")
	f.submitAndApprove(t, e.ID)
	f.saveTitle(t, e, f.author, "Outdated by a later save")

	status, raw := f.publishDraftAs(t, e.ID, f.admin, true, nil)
	wantApprovalRequired(t, "publish outdated draft without override", status, raw)
	override := map[string]any{"override_approval": true}
	if status, raw = f.publishDraftAs(t, e.ID, f.editor, true, override); status != http.StatusForbidden {
		t.Fatalf("editor session override: %d %s, want 403", status, raw)
	}
	if status, raw = f.publishDraftAs(t, e.ID, f.admin, false, override); status != http.StatusForbidden {
		t.Fatalf("administrator token override: %d %s, want 403", status, raw)
	}
	if got := f.liveTitle(t, e.ID); got != "Under review" {
		t.Fatalf("live title = %q, want it unchanged before the override", got)
	}
	if status, raw = f.publishDraftAs(t, e.ID, f.admin, true, override); status != http.StatusOK {
		t.Fatalf("administrator session override: %d %s", status, raw)
	}
	if got := f.liveTitle(t, e.ID); got != "Outdated by a later save" {
		t.Fatalf("live title = %q, want the draft applied", got)
	}
	if by := f.overriddenBy(t, e.ID); by == nil || *by != f.adminID {
		t.Fatalf("overridden_by = %v, want the administrator", by)
	}
}

// Publishing an entry that is already live applies no working draft, so it
// leaves the review round, its editors and the override record alone.
func TestRepublishLeavesReviewAlone(t *testing.T) {
	f := newGateFixture(t)
	e := f.livePost(t)
	f.requireApproval(t, true)
	f.saveTitle(t, e, f.editor, "Editor's draft")
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	editors := f.editorCount(t, e.ID)
	if editors == 0 {
		t.Fatal("no editor recorded for the draft save")
	}
	statusPath := "/api/v1/admin/entries/" + e.ID.String() + "/status"
	if status, raw := f.setStatus(t, e.ID, f.editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("republish: %d %s", status, raw)
	}
	if status, raw := f.sessionCall(t, http.MethodPost, statusPath, f.admin,
		map[string]any{"status": "published", "override_approval": true}, nil); status != http.StatusOK {
		t.Fatalf("republish with override: %d %s", status, raw)
	}
	if got := f.liveTitle(t, e.ID); got != "Under review" {
		t.Fatalf("live title = %q, want the draft not applied", got)
	}
	if got := f.editorCount(t, e.ID); got != editors {
		t.Fatalf("entry_review_editors rows = %d, want %d kept", got, editors)
	}
	// It is still a write, so the last republisher is recorded on the entry.
	if by := f.updatedBy(t, e.ID); by == nil || *by != f.adminID {
		t.Fatalf("updated_by after republish = %v, want the administrator", by)
	}
	if by := f.overriddenBy(t, e.ID); by != nil {
		t.Fatalf("overridden_by = %v, want no override recorded", by)
	}
	if got := f.entry(t, e.ID).ReviewState; got != content.ReviewInReview {
		t.Fatalf("review_state = %q, want in_review", got)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor,
		map[string]any{"expected_version": f.version(t, e.ID)}); status != http.StatusForbidden {
		t.Fatalf("editor approves own draft after republish: %d %s, want 403", status, raw)
	}
}

// Approve is a person's act at the admin: a token gets 403, the same user's
// session may approve. Request-changes stays open to tokens.
func TestApproveNeedsBrowserSession(t *testing.T) {
	f := newGateFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	body := map[string]any{"expected_version": f.version(t, e.ID), "expected_terms_version": 0}
	status, raw := apiRequest(t, f.app, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, body)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "browser session cookie") {
		t.Fatalf("approve with a token: %d %s, want 403", status, raw)
	}
	if status, raw = f.sessionCall(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, body,
		http.Header{"Authorization": {"Bearer " + f.editor}}); status != http.StatusForbidden {
		t.Fatalf("approve with a session and a token: %d %s, want 403", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, body); status != http.StatusOK {
		t.Fatalf("approve with a session: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{}); status != http.StatusOK {
		t.Fatalf("resubmit: %d %s", status, raw)
	}
	if status, raw := apiRequest(t, f.app, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.editor,
		map[string]any{"note": "Fix it"}); status != http.StatusOK {
		t.Fatalf("request changes with a token: %d %s", status, raw)
	}
}

// Approve checks the terms version the reviewer read, so tags changed while
// they read are not covered by the approval.
func TestApproveChecksExpectedTermsVersion(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	read := map[string]any{"expected_version": f.version(t, e.ID), "expected_terms_version": 0}
	f.setTerms(t, e.ID, f.author, f.tag(t).ID)
	status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, read)
	if status != http.StatusConflict || !strings.Contains(string(raw), `"code":"stale_version"`) {
		t.Fatalf("approve with the terms version read before a tag change: %d %s, want 409 stale_version", status, raw)
	}
	read["expected_terms_version"] = nil
	if status, _, raw = f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, read); status != http.StatusUnprocessableEntity {
		t.Fatalf("approve without expected_terms_version: %d %s, want 422", status, raw)
	}
	if status, _, raw = f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor,
		map[string]any{"expected_version": f.version(t, e.ID)}); status != http.StatusOK {
		t.Fatalf("approve with the current terms version: %d %s", status, raw)
	}
}

// Deleting a term an approved entry has changes its term set, so the approval
// no longer opens the gate.
func TestTermDeleteOutdatesApproval(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	single, bulk := f.draftPost(t, f.author), f.draftPost(t, f.author)
	singleTag, bulkTag := f.tag(t), f.tag(t)
	f.setTerms(t, single.ID, f.author, singleTag.ID)
	f.setTerms(t, bulk.ID, f.author, bulkTag.ID)
	f.submitAndApprove(t, single.ID)
	f.submitAndApprove(t, bulk.ID)

	if status, raw := apiRequest(t, f.app, http.MethodDelete, "/api/v1/admin/terms/"+singleTag.ID.String(), f.admin, nil); status >= 300 {
		t.Fatalf("delete tag: %d %s", status, raw)
	}
	status, raw := f.setStatus(t, single.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish after its tag was deleted", status, raw)

	if status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms/bulk-delete", f.admin,
		map[string]any{"term_ids": []uuid.UUID{bulkTag.ID}}); status >= 300 {
		t.Fatalf("bulk delete tag: %d %s", status, raw)
	}
	status, raw = f.setStatus(t, bulk.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish after its tag was bulk deleted", status, raw)
}

// Scheduling a live entry whose working draft was approved folds the draft in
// and keeps the approval, so the scheduler publishes it.
func TestApprovalGateScheduleLiveEntryWithApprovedDraft(t *testing.T) {
	f := newGateFixture(t)
	e := f.livePost(t)
	f.requireApproval(t, true)
	f.saveTitle(t, e, f.author, "Approved draft")
	f.submitAndApprove(t, e.ID)
	if status, raw := f.setStatus(t, e.ID, f.editor, map[string]any{"status": "scheduled", "publish_at": time.Now().Add(time.Hour)}); status != http.StatusOK {
		t.Fatalf("schedule: %d %s", status, raw)
	}
	if got := f.entry(t, e.ID).ReviewState; got != content.ReviewApproved {
		t.Fatalf("review_state after scheduling = %q, want approved", got)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET publish_at = now() - interval '1 minute' WHERE id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	runScheduler(t, f)
	got := f.entry(t, e.ID)
	if got.Status != "published" || got.Title != "Approved draft" {
		t.Fatalf("after the scheduler: status %q title %q, want published \"Approved draft\"", got.Status, got.Title)
	}
}

// The admin entry detail reports terms_version, which a term change raises,
// so a reviewer can send it to approve.
func TestEntryDetailReportsTermsVersion(t *testing.T) {
	f := newGateFixture(t)
	e := f.draftPost(t, f.author)
	before := f.entry(t, e.ID).TermsVersion
	if before == nil {
		t.Fatal("GET /entries/:id has no terms_version")
	}
	f.setTerms(t, e.ID, f.author, f.tag(t).ID)
	if after := f.entry(t, e.ID).TermsVersion; after == nil || *after != *before+1 {
		t.Fatalf("terms_version after a term change = %v, want %d", after, *before+1)
	}
}

// Bulk status goes through the gate with no override.
func TestBulkPublishNeedsApproval(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	approved, unapproved := f.draftPost(t, f.author), f.draftPost(t, f.author)
	f.submitAndApprove(t, approved.ID)
	results := f.bulk(t, map[string]any{"action": "status", "status": "published",
		"override_approval": true, "ids": []uuid.UUID{approved.ID, unapproved.ID}})
	if len(results) != 2 || !results[0].OK || results[1].OK || results[1].Error != "approval required" {
		t.Fatalf("bulk publish results = %+v, want the approved entry ok and the other refused", results)
	}
	if got := f.entry(t, unapproved.ID).Status; got != "draft" {
		t.Fatalf("unapproved entry status = %q, want draft", got)
	}
	if got := f.entry(t, approved.ID).Status; got != "published" {
		t.Fatalf("approved entry status = %q, want published", got)
	}
}

// Bulk add_tag changes the entry's term set, so it outdates the approval; an
// entry that already had the tag keeps it.
func TestBulkAddTagOutdatesApproval(t *testing.T) {
	f := newGateFixture(t)
	f.requireApproval(t, true)
	tag := f.tag(t)
	changed, tagged := f.draftPost(t, f.author), f.draftPost(t, f.author)
	f.setTerms(t, tagged.ID, f.author, tag.ID)
	f.submitAndApprove(t, changed.ID)
	f.submitAndApprove(t, tagged.ID)
	results := f.bulk(t, map[string]any{"action": "add_tag", "term_id": tag.ID, "ids": []uuid.UUID{changed.ID, tagged.ID}})
	if len(results) != 2 || !results[0].OK || !results[1].OK {
		t.Fatalf("bulk add_tag results = %+v, want both ok", results)
	}
	status, raw := f.setStatus(t, changed.ID, f.editor, map[string]any{"status": "published"})
	wantApprovalRequired(t, "publish after bulk add_tag", status, raw)
	if status, raw = f.setStatus(t, tagged.ID, f.editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish an entry that already had the tag: %d %s", status, raw)
	}
}

// TestCanDecideReviewFollowsApprovalGate checks the detail flag against
// approve under the rules from https://github.com/sillcms/sill/issues/364: a
// reviewer who edited the entry since it last went live gets false and a 403,
// and one who did not gets true and approves with the versions the detail
// reports.
func TestCanDecideReviewFollowsApprovalGate(t *testing.T) {
	f := newGateFixture(t)
	for _, tc := range []struct {
		name   string
		edited bool
		want   bool
	}{
		{"reviewer who edited the entry", true, false},
		{"reviewer who did not edit it", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := f.draftPost(t, f.author)
			if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
				t.Fatalf("submit: %d %s", status, raw)
			}
			if tc.edited {
				f.saveTitle(t, e, f.editor, "Reviewer's own edit")
			}
			got := f.entryAs(t, e.ID, f.editor)
			if got.CanDecideReview == nil || got.TermsVersion == nil {
				t.Fatalf("can_decide_review %v, terms_version %v; want both present", got.CanDecideReview, got.TermsVersion)
			}
			status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor,
				map[string]any{"expected_version": got.Version, "expected_terms_version": *got.TermsVersion})
			if *got.CanDecideReview != tc.want || (status == http.StatusOK) != tc.want {
				t.Errorf("can_decide_review %v, approve %d %s; want both %v", *got.CanDecideReview, status, raw, tc.want)
			}
		})
	}
}

// Acceptance checks 1 to 7 of https://github.com/sillcms/sill/issues/430:
// only a browser session turns Require approval off; a token may turn it on.
func TestRequireApprovalOffNeedsSession(t *testing.T) {
	f := newGateFixture(t)
	const path = "/api/v1/admin/settings"
	stored := func(t *testing.T) map[string]any {
		t.Helper()
		status, raw := apiRequest(t, f.app, http.MethodGet, path, f.admin, nil)
		if status != http.StatusOK {
			t.Fatalf("get settings: %d %s", status, raw)
		}
		return decodeData[map[string]any](t, raw)
	}
	wantStored := func(t *testing.T, key string, want bool) {
		t.Helper()
		if got := stored(t)[key]; got != want {
			t.Fatalf("%s = %v, want %v", key, got, want)
		}
	}
	tokenPut := func(t *testing.T, body map[string]any) (int, []byte) {
		t.Helper()
		return apiRequest(t, f.app, http.MethodPut, path, f.admin, body)
	}
	f.requireApproval(t, true)

	// Check 1.
	if status, raw := tokenPut(t, map[string]any{"require_approval": false}); status != http.StatusForbidden {
		t.Fatalf("token turns it off: %d %s, want 403", status, raw)
	}
	wantStored(t, "require_approval", true)

	// Check 2: nothing in the refused request is saved.
	if status, raw := f.sessionCall(t, http.MethodPut, path, f.admin, map[string]any{"require_approval": true, "scheduled_publishing": true}, nil); status != http.StatusOK {
		t.Fatalf("session turns scheduled publishing on: %d %s", status, raw)
	}
	if status, raw := tokenPut(t, map[string]any{"require_approval": false, "scheduled_publishing": false}); status != http.StatusForbidden {
		t.Fatalf("token turns it off with another change: %d %s, want 403", status, raw)
	}
	wantStored(t, "scheduled_publishing", true)
	wantStored(t, "require_approval", true)

	// Check 4: a session cookie sent with an Authorization header is not a
	// browser session.
	bearer := http.Header{"Authorization": {"Bearer " + f.admin}}
	if status, raw := f.sessionCall(t, http.MethodPut, path, f.admin, map[string]any{"require_approval": false}, bearer); status != http.StatusForbidden {
		t.Fatalf("session plus token turns it off: %d %s, want 403", status, raw)
	}
	wantStored(t, "require_approval", true)
	basic := http.Header{"Authorization": {"Basic x"}}
	if status, raw := f.sessionCall(t, http.MethodPut, path, f.admin, map[string]any{"require_approval": false}, basic); status != http.StatusForbidden {
		t.Fatalf("session plus Basic header turns it off: %d %s, want 403", status, raw)
	}
	wantStored(t, "require_approval", true)

	// Check 6: a token's save that omits the setting or repeats it is
	// unaffected. PUT rejects the read-only fields GET returns, so the
	// round trip leaves them out.
	readBack := func(t *testing.T) map[string]any {
		t.Helper()
		data := stored(t)
		delete(data, "default_language")
		delete(data, "effective_render_mode")
		delete(data, "ai_policy_default")
		delete(data, "cache_lifetime_default_seconds")
		return data
	}
	data := readBack(t)
	delete(data, "require_approval")
	if status, raw := tokenPut(t, data); status != http.StatusOK {
		t.Fatalf("token saves without require_approval: %d %s", status, raw)
	}
	data = readBack(t)
	if status, raw := tokenPut(t, data); status != http.StatusOK {
		t.Fatalf("token saves require_approval true: %d %s", status, raw)
	}
	wantStored(t, "require_approval", true)

	// Check 3.
	if status, raw := f.sessionCall(t, http.MethodPut, path, f.admin, map[string]any{"require_approval": false}, nil); status != http.StatusOK {
		t.Fatalf("session turns it off: %d %s", status, raw)
	}
	wantStored(t, "require_approval", false)

	// Check 7.
	if status, raw := tokenPut(t, map[string]any{"require_approval": false}); status != http.StatusOK {
		t.Fatalf("token keeps it off: %d %s", status, raw)
	}
	wantStored(t, "require_approval", false)

	// Check 5.
	if status, raw := tokenPut(t, map[string]any{"require_approval": true}); status != http.StatusOK {
		t.Fatalf("token turns it on: %d %s", status, raw)
	}
	wantStored(t, "require_approval", true)
}
