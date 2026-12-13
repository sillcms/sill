package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

type reviewFixture struct {
	app                         *fiber.App
	pool                        *pgxpool.Pool
	authorID, editorID          uuid.UUID
	author, editor, contributor string
	contributorID               uuid.UUID
	// sessions holds a browser session cookie for each token's user: approve
	// accepts only a session (https://github.com/sillcms/sill/issues/364).
	sessions map[string]string
}

func newReviewFixture(t *testing.T) reviewFixture {
	t.Helper()
	app, pool := testApp(t)
	f := reviewFixture{app: app, pool: pool, sessions: map[string]string{}}
	f.authorID, f.author = f.person(t, auth.RoleAuthor)
	f.editorID, f.editor = f.person(t, auth.RoleEditor)
	f.contributorID, f.contributor = f.person(t, auth.RoleContributor)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Eve Editor' WHERE id = $1`, f.editorID); err != nil {
		t.Fatal(err)
	}
	return f
}

// draftPost creates a draft post owned by the token's user.
func (f reviewFixture) draftPost(t *testing.T, token string) content.Entry {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "post", "slug": "review-" + uuid.NewString()[:8], "lang": "en", "title": "Under review"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	return decodeData[content.Entry](t, raw)
}

// person creates a user with a personal token and a browser session; review
// approves with the session.
func (f reviewFixture) person(t *testing.T, role auth.Role) (uuid.UUID, string) {
	t.Helper()
	store := auth.NewStore(f.pool)
	email := uuid.NewString() + "@example.test"
	u, err := store.CreateUser(t.Context(), email, "Person", role)
	if err != nil {
		t.Fatal(err)
	}
	reset, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	const password = "correct horse battery"
	if err := store.ResetPassword(t.Context(), reset, password); err != nil {
		t.Fatal(err)
	}
	cookie := ""
	status, raw, header := apiRequestHeader(t, f.app, http.MethodPost, "/api/v1/admin/session", "",
		map[string]any{"email": email, "password": password}, http.Header{auth.CSRFHeader: {"1"}})
	for _, line := range header.Values("Set-Cookie") {
		if c, err := http.ParseSetCookie(line); err == nil && c.Name == auth.SessionCookieName && c.Value != "" {
			cookie = c.Value
		}
	}
	if status != http.StatusOK || cookie == "" {
		t.Fatalf("login: %d %s", status, raw)
	}
	id := u.ID
	// The token is made after the password reset, which revokes tokens.
	token, _, err := store.CreateToken(t.Context(), id, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.sessions[token] = cookie
	return id, token
}

// review sends a review request as the token's user. An approve goes through
// the user's browser session, and sends the terms_version the admin entry
// detail reports unless body names one.
func (f reviewFixture) review(t *testing.T, method, path, token string, body any) (int, content.Review, []byte) {
	t.Helper()
	var status int
	var raw []byte
	if strings.HasSuffix(path, "/approve") {
		status, raw = f.approve(t, path, token, body)
	} else {
		status, raw = apiRequest(t, f.app, method, path, token, body)
	}
	var r content.Review
	if status == http.StatusOK {
		r = decodeData[content.Review](t, raw)
	}
	return status, r, raw
}

func (f reviewFixture) entry(t *testing.T, id uuid.UUID) content.Entry {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/entries/"+id.String(), f.editor, nil)
	if status != http.StatusOK {
		t.Fatalf("get entry: %d %s", status, raw)
	}
	return decodeData[content.Entry](t, raw)
}

func (f reviewFixture) approve(t *testing.T, path, token string, body any) (int, []byte) {
	t.Helper()
	if _, ok := f.sessions[token]; !ok {
		t.Fatalf("approve: no browser session for this token")
	}
	in, _ := body.(map[string]any)
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	if _, ok := out["expected_terms_version"]; !ok {
		// The reviewer reads it from the admin entry detail, as the admin does.
		id := uuid.MustParse(strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/admin/entries/"), "/review/approve"))
		e := f.entry(t, id)
		if e.TermsVersion == nil {
			t.Fatalf("approve: GET /entries/%s has no terms_version", id)
		}
		out["expected_terms_version"] = *e.TermsVersion
	}
	return f.sessionCall(t, http.MethodPost, path, token, out, nil)
}

// sessionCall sends a request with the token's user's browser session cookie
// and no Authorization header unless header sets one, as the admin does.
func (f reviewFixture) sessionCall(t *testing.T, method, path, token string, body any, header http.Header) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessions[token]})
	resp, err := f.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func reviewPath(id uuid.UUID, rest string) string {
	return "/api/v1/admin/entries/" + id.String() + "/review" + rest
}

func TestReviewSubmitApproveAndGoStale(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)

	// Check 2: a contributor who can't edit A's post is refused on reviewer_id.
	status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.contributorID})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "reviewer_id") {
		t.Fatalf("submit with contributor reviewer: %d %s, want 422 on reviewer_id", status, raw)
	}
	if got := f.entry(t, e.ID); got.ReviewState != content.ReviewDraft {
		t.Fatalf("after refused submit review_state = %q, want draft", got.ReviewState)
	}
	var assigned int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_assignments WHERE entry_id = $1`, e.ID).Scan(&assigned); err != nil || assigned != 0 {
		t.Fatalf("assignments after refused submit = %d (%v), want 0", assigned, err)
	}

	// Check 1.
	status, r, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID})
	if status != http.StatusOK || r.State != content.ReviewInReview {
		t.Fatalf("submit: %d %s", status, raw)
	}
	status, raw = apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/entries?limit=100&review_state=in_review", f.editor, nil)
	if status != http.StatusOK {
		t.Fatalf("list in_review: %d %s", status, raw)
	}
	var listed *content.Entry
	for _, item := range decodeData[[]content.Entry](t, raw) {
		if item.ReviewState != content.ReviewInReview {
			t.Fatalf("review_state filter listed %s in %q", item.ID, item.ReviewState)
		}
		if item.ID == e.ID {
			listed = &item
		}
	}
	if listed == nil || listed.ReviewerName == nil || *listed.ReviewerName != "Eve Editor" {
		t.Fatalf("in_review list entry = %+v, want the post with reviewer Eve Editor", listed)
	}
	if status, raw = apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/entries?review_state=nope", f.editor, nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("bad review_state filter: %d %s, want 422", status, raw)
	}

	// Check 3. A save first gives the entry an older version to go stale on.
	status, raw = putEntry(t, f.app, f.pool, e.ID, f.author,
		map[string]any{"type": "post", "slug": e.Slug, "lang": "en", "title": "Under review"})
	if status != http.StatusOK {
		t.Fatalf("save: %d %s", status, raw)
	}
	version := f.entry(t, e.ID).Version
	if status, _, raw = f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": version - 1}); status != http.StatusConflict {
		t.Fatalf("approve stale version: %d %s, want 409", status, raw)
	}
	status, r, raw = f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": version})
	if status != http.StatusOK || r.State != content.ReviewApproved {
		t.Fatalf("approve: %d %s", status, raw)
	}
	var approvedVersion int
	if err := f.pool.QueryRow(t.Context(), `SELECT approved_version FROM entry_reviews WHERE entry_id = $1`, e.ID).Scan(&approvedVersion); err != nil {
		t.Fatal(err)
	}
	if approvedVersion != version {
		t.Fatalf("approved_version = %d, want %d", approvedVersion, version)
	}

	// Check 4.
	status, raw = putEntry(t, f.app, f.pool, e.ID, f.author,
		map[string]any{"type": "post", "slug": e.Slug, "lang": "en", "title": "Under review, edited"})
	if status != http.StatusOK {
		t.Fatalf("save: %d %s", status, raw)
	}
	got := f.entry(t, e.ID)
	if got.ReviewState != content.ReviewApprovalOutdated {
		t.Fatalf("after save review_state = %q, want approval_outdated", got.ReviewState)
	}
	status, r, raw = f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": got.Version})
	if status != http.StatusOK || r.State != content.ReviewApproved || f.entry(t, e.ID).ReviewState != content.ReviewApproved {
		t.Fatalf("re-approve: %d %s", status, raw)
	}
}

func TestReviewRequestChangesAndResubmit(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.editor, map[string]any{"note": "  "}); status != http.StatusUnprocessableEntity {
		t.Fatalf("request changes without note: %d %s, want 422", status, raw)
	}
	status, r, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.editor, map[string]any{"note": "Fix the intro"})
	if status != http.StatusOK || r.State != content.ReviewChangesRequested || r.Note != "Fix the intro" {
		t.Fatalf("request changes: %d %s", status, raw)
	}
	if got := f.entry(t, e.ID); got.ReviewState != content.ReviewChangesRequested || got.ReviewNote != "Fix the intro" {
		t.Fatalf("entry review = %q %q", got.ReviewState, got.ReviewNote)
	}
	status, r, raw = f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{})
	if status != http.StatusOK || r.State != content.ReviewInReview || r.ReviewerID == nil || *r.ReviewerID != f.editorID {
		t.Fatalf("resubmit: %d %s", status, raw)
	}
}

func TestReviewWhoMayDecide(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	version := f.entry(t, e.ID).Version
	approve := map[string]any{"expected_version": version}
	for name, token := range map[string]string{"submitter": f.author, "contributor": f.contributor} {
		if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), token, approve); status != http.StatusForbidden {
			t.Errorf("%s approve: %d %s, want 403", name, status, raw)
		}
	}
	// A second editor is not the assigned reviewer.
	_, other := f.person(t, auth.RoleEditor)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), other, approve); status != http.StatusForbidden {
		t.Errorf("unassigned editor approve: %d %s, want 403", status, raw)
	}

	// An editor's own entry, with no reviewer and with themselves as reviewer.
	for _, body := range []map[string]any{{}, {"reviewer_id": f.editorID}} {
		own := f.draftPost(t, f.editor)
		if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, ""), f.editor, body); status != http.StatusOK {
			t.Fatalf("editor submit %v: %d %s", body, status, raw)
		}
		v := f.entry(t, own.ID).Version
		if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, "/approve"), f.editor, map[string]any{"expected_version": v}); status != http.StatusForbidden {
			t.Errorf("editor approves own submission %v: %d %s, want 403", body, status, raw)
		}
		if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, "/request-changes"), f.editor, map[string]any{"note": "x"}); status != http.StatusForbidden {
			t.Errorf("editor requests changes on own submission %v: %d %s, want 403", body, status, raw)
		}
		if body["reviewer_id"] == nil {
			// With no reviewer, another editor may decide.
			if status, _, raw := f.review(t, http.MethodPost, reviewPath(own.ID, "/approve"), other, map[string]any{"expected_version": v}); status != http.StatusOK {
				t.Errorf("other editor approves unassigned review: %d %s", status, raw)
			}
		}
	}
}

func TestReviewEndsWhenDraftIsPublished(t *testing.T) {
	f := newReviewFixture(t)
	e := publishedPage(t, f.app, f.author, "review-live-"+uuid.NewString()[:8], "Live")
	status, raw := putEntry(t, f.app, f.pool, e.ID, f.author, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Draft text"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	version := f.entry(t, e.ID).Version
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.editor, map[string]any{"expected_version": version}); status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, raw)
	}
	status, raw, _ = apiRequestHeader(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/draft/publish", f.author, nil,
		http.Header{"If-Match": {strconv.Quote(strconv.Itoa(version))}})
	if status != http.StatusOK {
		t.Fatalf("publish draft: %d %s", status, raw)
	}
	got := f.entry(t, e.ID)
	if got.Title != "Draft text" || got.HasDraft || got.ReviewState != content.ReviewDraft {
		t.Fatalf("after publish: title %q has_draft %v review_state %q", got.Title, got.HasDraft, got.ReviewState)
	}
}

func TestReviewerRemovalAndWithdraw(t *testing.T) {
	f := newReviewFixture(t)

	// Check 8.
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	before := time.Now().Add(-time.Minute)
	status, raw := apiRequest(t, f.app, http.MethodDelete, "/api/v1/admin/entries/"+e.ID.String()+"/assignees/"+f.editorID.String(), f.author, nil)
	if status != http.StatusOK {
		t.Fatalf("remove reviewer: %d %s", status, raw)
	}
	if got := f.entry(t, e.ID); got.ReviewState != content.ReviewDraft {
		t.Fatalf("after reviewer removal review_state = %q, want draft", got.ReviewState)
	}
	var resetBy *uuid.UUID
	var resetAt *time.Time
	if err := f.pool.QueryRow(t.Context(), `SELECT reset_by, reset_at FROM entry_reviews WHERE entry_id = $1`, e.ID).Scan(&resetBy, &resetAt); err != nil {
		t.Fatal(err)
	}
	if resetBy == nil || *resetBy != f.authorID || resetAt == nil || resetAt.Before(before) {
		t.Fatalf("reset_by %v reset_at %v, want the author just now", resetBy, resetAt)
	}

	// Check 9.
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("resubmit: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodDelete, reviewPath(e.ID, ""), f.contributor, nil); status != http.StatusForbidden {
		t.Fatalf("contributor withdraw: %d %s, want 403", status, raw)
	}
	status, r, raw := f.review(t, http.MethodDelete, reviewPath(e.ID, ""), f.author, nil)
	if status != http.StatusOK || r.State != content.ReviewDraft || f.entry(t, e.ID).ReviewState != content.ReviewDraft {
		t.Fatalf("submitter withdraw: %d %s", status, raw)
	}
}

// Publishing ignores review state until the Require approval gate (#364).
func TestPublishIgnoresReviewState(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", f.editor, map[string]any{"status": "published"})
	if status != http.StatusOK {
		t.Fatalf("publish an in_review entry: %d %s, want 200", status, raw)
	}

	// Check 12: the public entry carries no review fields.
	status, raw = apiRequest(t, f.app, http.MethodGet, "/api/public/v1/entries/post/en/"+e.Slug, "", nil)
	if status != http.StatusOK {
		t.Fatalf("public read: %d %s", status, raw)
	}
	var out struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	for key := range out.Data {
		if strings.HasPrefix(key, "review") {
			t.Errorf("public entry has %q", key)
		}
	}
	status, raw = apiRequest(t, f.app, http.MethodGet, "/api/public/v1/entries?type=post&lang=en", "", nil)
	if status != http.StatusOK || strings.Contains(string(raw), `"review_`) {
		t.Fatalf("public list: %d, carries review fields: %v", status, strings.Contains(string(raw), `"review_`))
	}
}

// A reviewer must still be able to edit the entry to decide a round. Here the
// reviewer is the contributor who wrote the draft: once it is published they
// can no longer edit it, so a later round with the same reviewer is refused.
func TestReviewerWhoCannotEditMayNotDecide(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.contributor)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.editor, map[string]any{"reviewer_id": f.contributorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	// The contributor wrote the draft, so they may not approve it.
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.contributor,
		map[string]any{"expected_version": f.entry(t, e.ID).Version}); status != http.StatusForbidden {
		t.Fatalf("contributor approves own draft: %d %s, want 403", status, raw)
	}
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", f.editor, map[string]any{"status": "published"})
	if status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
	status, r, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.editor, map[string]any{})
	if status != http.StatusOK || r.ReviewerID == nil || *r.ReviewerID != f.contributorID {
		t.Fatalf("resubmit keeping the reviewer: %d %s", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/approve"), f.contributor,
		map[string]any{"expected_version": f.entry(t, e.ID).Version}); status != http.StatusForbidden {
		t.Errorf("contributor approves published entry: %d %s, want 403", status, raw)
	}
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, "/request-changes"), f.contributor, map[string]any{"note": "x"}); status != http.StatusForbidden {
		t.Errorf("contributor requests changes on published entry: %d %s, want 403", status, raw)
	}
	if got := f.entry(t, e.ID); got.ReviewState != content.ReviewInReview {
		t.Fatalf("review_state = %q, want in_review", got.ReviewState)
	}
}

// A submitter who can no longer reach the entry may not withdraw its round.
func TestWithdrawNeedsEntryAccess(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, e.ID, f.editorID); err != nil {
		t.Fatal(err)
	}
	if status, _, raw := f.review(t, http.MethodDelete, reviewPath(e.ID, ""), f.author, nil); status != http.StatusForbidden {
		t.Fatalf("former author withdraws: %d %s, want 403", status, raw)
	}
	if got := f.entry(t, e.ID); got.ReviewState != content.ReviewInReview {
		t.Fatalf("review_state = %q, want in_review", got.ReviewState)
	}
}

// Changing or clearing the reviewer through PUT assignees ends a round in
// review, as removing the reviewer does; keeping the reviewer does not.
func TestReassigningReviewerEndsRound(t *testing.T) {
	f := newReviewFixture(t)
	otherID, _ := userToken(t, f.pool, "editor")
	due := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	for name, body := range map[string]map[string]any{
		"changed": {"reviewer_id": otherID},
		"cleared": {"due_at": due},
	} {
		e := f.draftPost(t, f.author)
		assignees := "/api/v1/admin/entries/" + e.ID.String() + "/assignees"
		if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
			t.Fatalf("%s: submit: %d %s", name, status, raw)
		}
		// Keeping the reviewer while setting a due date leaves the round open.
		if status, raw := apiRequest(t, f.app, http.MethodPut, assignees, f.author, map[string]any{"reviewer_id": f.editorID, "due_at": due}); status != http.StatusOK {
			t.Fatalf("%s: keep reviewer: %d %s", name, status, raw)
		}
		if got := f.entry(t, e.ID); got.ReviewState != content.ReviewInReview {
			t.Fatalf("%s: after keeping the reviewer review_state = %q, want in_review", name, got.ReviewState)
		}
		before := time.Now().Add(-time.Minute)
		if status, raw := apiRequest(t, f.app, http.MethodPut, assignees, f.author, body); status != http.StatusOK {
			t.Fatalf("%s: reassign: %d %s", name, status, raw)
		}
		if got := f.entry(t, e.ID); got.ReviewState != content.ReviewDraft {
			t.Fatalf("%s: review_state = %q, want draft", name, got.ReviewState)
		}
		var resetBy *uuid.UUID
		var resetAt *time.Time
		if err := f.pool.QueryRow(t.Context(), `SELECT reset_by, reset_at FROM entry_reviews WHERE entry_id = $1`, e.ID).Scan(&resetBy, &resetAt); err != nil {
			t.Fatal(err)
		}
		if resetBy == nil || *resetBy != f.authorID || resetAt == nil || resetAt.Before(before) {
			t.Fatalf("%s: reset_by %v reset_at %v, want the author just now", name, resetBy, resetAt)
		}
	}
}
