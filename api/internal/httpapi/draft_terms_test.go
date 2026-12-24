package httpapi

import (
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/terms"
)

// draftTermsCase is a published entry tagged t1 while the gate is on, and a
// second tag t2 that is not on it yet.
type draftTermsCase struct {
	entry  content.Entry
	t1, t2 terms.Term
}

func (f gateFixture) draftTermsCase(t *testing.T) draftTermsCase {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	c := draftTermsCase{entry: f.livePost(t), t1: f.tag(t), t2: f.tag(t)}
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID)
	return c
}

// publicShows reports whether the public entry page carries the tag, and
// whether the tag's public archive lists the entry.
func (f gateFixture) publicShows(t *testing.T, e content.Entry, tag terms.Term) (onPage, inArchive bool) {
	t.Helper()
	status, page := apiRequest(t, f.app, http.MethodGet, "/api/public/v1/entries/post/en/"+e.Slug, "", nil)
	if status != http.StatusOK {
		t.Fatalf("public entry: %d %s", status, page)
	}
	status, archive := apiRequest(t, f.app, http.MethodGet, "/api/public/v1/terms/tag/en/"+tag.Slug+"/entries", "", nil)
	if status != http.StatusOK {
		t.Fatalf("public archive: %d %s", status, archive)
	}
	return strings.Contains(string(page), tag.ID.String()), strings.Contains(string(archive), e.ID.String())
}

func (f gateFixture) wantPublicTags(t *testing.T, what string, c draftTermsCase, want bool) {
	t.Helper()
	onPage, inArchive := f.publicShows(t, c.entry, c.t2)
	if onPage != want || inArchive != want {
		t.Fatalf("%s: t2 on the page %v, entry in t2's archive %v, want %v", what, onPage, inArchive, want)
	}
	if onPage, _ := f.publicShows(t, c.entry, c.t1); !onPage {
		t.Fatalf("%s: the page lost t1", what)
	}
}

func (f gateFixture) adminTermIDs(t *testing.T, id uuid.UUID) []uuid.UUID {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/entries/"+id.String()+"/terms", f.editor, nil)
	if status != http.StatusOK {
		t.Fatalf("get terms: %d %s", status, raw)
	}
	var ids []uuid.UUID
	for _, term := range decodeData[[]terms.Term](t, raw) {
		ids = append(ids, term.ID)
	}
	return ids
}

func sameIDs(got []uuid.UUID, want ...uuid.UUID) bool {
	return len(got) == len(want) && !slices.ContainsFunc(want, func(id uuid.UUID) bool { return !slices.Contains(got, id) })
}

// Acceptance checks 1, 2, 5 and 9 of https://github.com/sillcms/sill/issues/404.
func TestLiveTermChangeWaitsInDraft(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	version := f.version(t, c.entry.ID)
	termsVersion := *f.entry(t, c.entry.ID).TermsVersion

	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	f.wantPublicTags(t, "after the term change", c, false)
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, c.t1.ID, c.t2.ID) {
		t.Fatalf("admin terms = %v, want t1 and t2", got)
	}
	got := f.entry(t, c.entry.ID)
	if !got.HasDraft || *got.TermsVersion != termsVersion+1 {
		t.Fatalf("has_draft %v terms_version %d, want a draft and %d", got.HasDraft, *got.TermsVersion, termsVersion+1)
	}

	// Check 9: the term change left the version alone.
	if status, raw, _ := apiRequestHeader(t, f.app, http.MethodPut, "/api/v1/admin/entries/"+c.entry.ID.String(), f.author,
		map[string]any{"type": "post", "slug": c.entry.Slug, "lang": "en", "title": "Saved after the term change"},
		http.Header{"If-Match": {strconv.Quote(strconv.Itoa(version))}}); status != http.StatusOK {
		t.Fatalf("save with the version read before the term change: %d %s", status, raw)
	}

	// Check 5.
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	read := f.entry(t, c.entry.ID)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, "/approve"), f.editor,
		map[string]any{"expected_version": read.Version, "expected_terms_version": *read.TermsVersion}); status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, raw)
	}
	if resp := draftRequest(t, f.app, http.MethodPost, c.entry.ID, "/draft/publish", f.editor, f.version(t, c.entry.ID)); resp.status != http.StatusOK {
		t.Fatalf("publish draft: %d %s", resp.status, resp.body)
	}
	f.wantPublicTags(t, "after the draft is published", c, true)
	if got := f.entry(t, c.entry.ID).ReviewState; got == content.ReviewApprovalOutdated {
		t.Fatalf("review_state after publishing = %q", got)
	}
}

// Acceptance check 6.
func TestDraftTermChangeAfterApprovalBlocksPublish(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.saveTitle(t, c.entry, f.author, "Approved change")
	f.submitAndApprove(t, c.entry.ID)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)

	resp := draftRequest(t, f.app, http.MethodPost, c.entry.ID, "/draft/publish", f.editor, f.version(t, c.entry.ID))
	wantApprovalRequired(t, "publish a draft whose terms changed after approval", resp.status, resp.body)
	f.wantPublicTags(t, "after the refused publish", c, false)
}

// Acceptance check 7: the term change comes before the approval.
func TestScheduledDraftPublishesDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	read := f.entry(t, c.entry.ID)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, "/approve"), f.editor,
		map[string]any{"expected_version": read.Version, "expected_terms_version": *read.TermsVersion}); status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, raw)
	}
	f.scheduleDraftDue(t, c.entry.ID)
	f.wantPublicTags(t, "before the scheduler", c, false)
	runScheduler(t, f)
	f.wantPublicTags(t, "after the scheduler", c, true)
}

// Acceptance check 8.
func TestDiscardDraftDropsTermChange(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	if resp := draftRequest(t, f.app, http.MethodDelete, c.entry.ID, "/draft", f.author, f.version(t, c.entry.ID)); resp.status != http.StatusOK {
		t.Fatalf("discard draft: %d %s", resp.status, resp.body)
	}
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, c.t1.ID) {
		t.Fatalf("admin terms after discard = %v, want t1 only", got)
	}
	f.wantPublicTags(t, "after discard", c, false)
}

// Acceptance check 4.
func TestBulkAddTagOnLiveEntryWaitsInDraft(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	results := f.bulk(t, map[string]any{"action": "add_tag", "term_id": c.t2.ID, "ids": []uuid.UUID{c.entry.ID}})
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("bulk add_tag results = %+v, want ok", results)
	}
	f.wantPublicTags(t, "after bulk add_tag", c, false)
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, c.t1.ID, c.t2.ID) {
		t.Fatalf("admin terms = %v, want t1 and t2", got)
	}
	if got := f.entry(t, c.entry.ID); !got.HasDraft || got.ReviewState == content.ReviewApproved {
		t.Fatalf("has_draft %v review_state %q, want a draft", got.HasDraft, got.ReviewState)
	}
}

// Acceptance checks 10 and 11: with the gate off, or on an entry that is not
// live, the terms change at once.
func TestTermChangeLiveWithoutGate(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	f.wantPublicTags(t, "with the gate off", c, true)
	if f.entry(t, c.entry.ID).HasDraft {
		t.Fatal("a term change with the gate off made a working draft")
	}

	f.requireApproval(t, true)
	draft := f.draftPost(t, f.author)
	f.setTerms(t, draft.ID, f.author, c.t2.ID)
	var live []uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT array_agg(term_id) FROM entry_terms WHERE entry_id = $1`, draft.ID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if !sameIDs(live, c.t2.ID) {
		t.Fatalf("draft entry's terms = %v, want t2 at once", live)
	}
}

// Unpublishing folds the draft's terms into the entry, as it does the rest
// of the draft.
func TestUnpublishFoldsDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t2.ID)
	if status, raw := f.setStatus(t, c.entry.ID, f.editor, map[string]any{"status": "draft"}); status != http.StatusOK {
		t.Fatalf("unpublish: %d %s", status, raw)
	}
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, c.t2.ID) {
		t.Fatalf("terms after unpublish = %v, want t2", got)
	}
	if f.entry(t, c.entry.ID).HasDraft {
		t.Fatal("unpublished entry still has a working draft")
	}
}

// Merging a term moves it in working drafts' term sets too, and outdates an
// approval of the old set.
func TestMergeMovesDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	kept := f.tag(t)
	before := *f.entry(t, c.entry.ID).TermsVersion
	if status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms/"+c.t2.ID.String()+"/merge", f.admin,
		map[string]any{"into_id": kept.ID}); status != http.StatusOK {
		t.Fatalf("merge: %d %s", status, raw)
	}
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, c.t1.ID, kept.ID) {
		t.Fatalf("admin terms after merge = %v, want t1 and the kept term", got)
	}
	if after := *f.entry(t, c.entry.ID).TermsVersion; after != before+1 {
		t.Fatalf("terms_version after merge = %d, want %d", after, before+1)
	}
}

// A copy of a live entry takes its working draft's terms along with the
// draft's content.
func TestDuplicateCopiesDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/entries/"+c.entry.ID.String()+"/duplicate", f.editor, nil)
	if status != http.StatusCreated {
		t.Fatalf("duplicate: %d %s", status, raw)
	}
	copied := decodeData[content.Entry](t, raw)
	if got := f.adminTermIDs(t, copied.ID); !sameIDs(got, c.t1.ID, c.t2.ID) {
		t.Fatalf("copy's terms = %v, want the draft's t1 and t2", got)
	}
}

// While a working draft changes the entry's language, its terms use the new
// language and survive the publish.
func TestDraftLanguageChangeKeepsDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.requireApproval(t, true)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	if status, raw := putEntry(t, f.app, f.pool, c.entry.ID, f.author,
		map[string]any{"type": "post", "slug": c.entry.Slug, "lang": "de", "title": "Auf Deutsch"}); status != http.StatusOK {
		t.Fatalf("save draft in German: %d %s", status, raw)
	}
	if got := f.adminTermIDs(t, c.entry.ID); len(got) != 0 {
		t.Fatalf("draft terms after the language change = %v, want none", got)
	}
	german := func() terms.Term {
		status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms", f.editor,
			map[string]any{"taxonomy": "tag", "lang": "de", "slug": "de-" + uuid.NewString()[:8], "name": "Deutsch"})
		if status != http.StatusCreated {
			t.Fatalf("create German tag: %d %s", status, raw)
		}
		return decodeData[terms.Term](t, raw)
	}
	de1, de2 := german(), german()
	f.setTerms(t, c.entry.ID, f.author, de1.ID)
	if results := f.bulk(t, map[string]any{"action": "add_tag", "term_id": de2.ID, "ids": []uuid.UUID{c.entry.ID}}); len(results) != 1 || !results[0].OK {
		t.Fatalf("bulk add_tag of a German tag = %+v, want ok", results)
	}
	// The editor tagged the draft in bulk, so the administrator reviews it.
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, ""), f.author, map[string]any{"reviewer_id": f.adminID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	read := f.entry(t, c.entry.ID)
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(c.entry.ID, "/approve"), f.admin,
		map[string]any{"expected_version": read.Version, "expected_terms_version": *read.TermsVersion}); status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, raw)
	}
	if resp := draftRequest(t, f.app, http.MethodPost, c.entry.ID, "/draft/publish", f.admin, f.version(t, c.entry.ID)); resp.status != http.StatusOK {
		t.Fatalf("publish draft: %d %s", resp.status, resp.body)
	}
	var live []uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT array_agg(term_id) FROM entry_terms WHERE entry_id = $1`, c.entry.ID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if !sameIDs(live, de1.ID, de2.ID) {
		t.Fatalf("live terms after publishing = %v, want the two German tags", live)
	}
}

// A draft that changes language before any term change starts from no terms,
// not from the live entry's terms in the old language: the admin shows none,
// a German term can be set and a bulk German tag adds only itself.
func TestDraftLanguageChangeWithoutDraftTerms(t *testing.T) {
	f := newGateFixture(t)
	c := f.draftTermsCase(t)
	f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
	f.requireApproval(t, true)
	if status, raw := putEntry(t, f.app, f.pool, c.entry.ID, f.author,
		map[string]any{"type": "post", "slug": c.entry.Slug, "lang": "de", "title": "Auf Deutsch"}); status != http.StatusOK {
		t.Fatalf("save draft in German: %d %s", status, raw)
	}
	if got := f.adminTermIDs(t, c.entry.ID); len(got) != 0 {
		t.Fatalf("admin terms after the language change = %v, want none", got)
	}
	german := func() terms.Term {
		status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms", f.editor,
			map[string]any{"taxonomy": "tag", "lang": "de", "slug": "de-" + uuid.NewString()[:8], "name": "Deutsch"})
		if status != http.StatusCreated {
			t.Fatalf("create German tag: %d %s", status, raw)
		}
		return decodeData[terms.Term](t, raw)
	}
	de1, de2 := german(), german()
	if results := f.bulk(t, map[string]any{"action": "add_tag", "term_id": de1.ID, "ids": []uuid.UUID{c.entry.ID}}); len(results) != 1 || !results[0].OK {
		t.Fatalf("bulk add_tag of a German tag = %+v, want ok", results)
	}
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, de1.ID) {
		t.Fatalf("admin terms after the bulk tag = %v, want only the German tag", got)
	}
	f.setTerms(t, c.entry.ID, f.author, de1.ID, de2.ID)
	if got := f.adminTermIDs(t, c.entry.ID); !sameIDs(got, de1.ID, de2.ID) {
		t.Fatalf("admin terms = %v, want the two German tags", got)
	}
	f.wantPublicTags(t, "while the German draft waits", c, true)
}

// Migration 00095 gives a draft saved before it in another language than its
// entry the term set saveDraft would: the live terms in the draft's language,
// none when the entry has none in it.
func TestDraftTermsMigrationBackfillsLanguageChange(t *testing.T) {
	f := newGateFixture(t)
	withGerman, englishOnly := f.draftTermsCase(t), f.draftTermsCase(t)
	status, raw := apiRequest(t, f.app, http.MethodPost, "/api/v1/admin/terms", f.editor,
		map[string]any{"taxonomy": "tag", "lang": "de", "slug": "de-" + uuid.NewString()[:8], "name": "Deutsch"})
	if status != http.StatusCreated {
		t.Fatalf("create German tag: %d %s", status, raw)
	}
	de := decodeData[terms.Term](t, raw)
	// Older data can hold a live term in another language than the entry.
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, withGerman.entry.ID, de.ID); err != nil {
		t.Fatal(err)
	}
	f.requireApproval(t, true)
	for _, c := range []draftTermsCase{withGerman, englishOnly} {
		if status, raw := putEntry(t, f.app, f.pool, c.entry.ID, f.author,
			map[string]any{"type": "post", "slug": c.entry.Slug, "lang": "de", "title": "Auf Deutsch"}); status != http.StatusOK {
			t.Fatalf("save draft in German: %d %s", status, raw)
		}
		// The draft as saved before the migration: no term set of its own.
		if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET has_terms = false WHERE entry_id = $1`, c.entry.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(t.Context(), `DELETE FROM entry_draft_terms WHERE entry_id = $1`, c.entry.ID); err != nil {
			t.Fatal(err)
		}
	}

	body, err := os.ReadFile("../db/migrations/00095_entry_draft_terms.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(body), "-- +goose Down")
	for range 2 { // rerunnable
		if _, err := f.pool.Exec(t.Context(), up); err != nil {
			t.Fatalf("run migration 00095: %v", err)
		}
	}

	if got := f.adminTermIDs(t, withGerman.entry.ID); !sameIDs(got, de.ID) {
		t.Fatalf("terms of the German draft = %v, want only the German tag", got)
	}
	if got := f.adminTermIDs(t, englishOnly.entry.ID); len(got) != 0 {
		t.Fatalf("terms of the German draft of an English-only entry = %v, want none", got)
	}
}

// A term change holds a scheduled draft for review, as a content change does,
// so the scheduler never publishes terms its scheduler did not see.
func TestScheduledDraftTermChangeNeedsReview(t *testing.T) {
	for _, gate := range []bool{false, true} {
		t.Run("require_approval="+strconv.FormatBool(gate), func(t *testing.T) {
			f := newGateFixture(t)
			c := f.draftTermsCase(t)
			f.requireApproval(t, gate)
			f.saveTitle(t, c.entry, f.author, "Scheduled change")
			if gate {
				f.submitAndApprove(t, c.entry.ID)
			}
			f.scheduleDraftDue(t, c.entry.ID)
			if !gate {
				// With the gate off, a term change goes to the draft only
				// once the draft holds a term set.
				if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET has_terms = true WHERE entry_id = $1`, c.entry.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := f.pool.Exec(t.Context(), `INSERT INTO entry_draft_terms (entry_id, term_id) VALUES ($1, $2)`, c.entry.ID, c.t1.ID); err != nil {
					t.Fatal(err)
				}
			}
			f.setTerms(t, c.entry.ID, f.author, c.t1.ID, c.t2.ID)
			if held, reason := f.draftNeedsReview(t, c.entry.ID); !held || reason == nil {
				t.Fatalf("needs_review %v reason %v after the term change, want held", held, reason)
			}
			runScheduler(t, f)
			f.wantPublicTags(t, "after the scheduler", c, false)
			if held, _ := f.draftNeedsReview(t, c.entry.ID); !held {
				t.Fatal("the scheduler published a draft whose terms changed after scheduling")
			}
		})
	}
}
