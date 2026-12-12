package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func textBlock(key, text string) map[string]any {
	return map[string]any{"_type": "block", "_key": key, "style": "normal", "markDefs": []any{},
		"children": []any{map[string]any{"_type": "span", "_key": key + "s", "text": text, "marks": []any{}}}}
}

func (f reviewFixture) threads(t *testing.T, entryID uuid.UUID, token string) []content.ReviewThread {
	t.Helper()
	status, raw := apiRequest(t, f.app, http.MethodGet, reviewPath(entryID, "/threads"), token, nil)
	if status != http.StatusOK {
		t.Fatalf("list threads: %d %s", status, raw)
	}
	return decodeData[[]content.ReviewThread](t, raw)
}

func (f reviewFixture) setBody(t *testing.T, e content.Entry, blocks ...any) {
	t.Helper()
	status, raw := putEntry(t, f.app, f.pool, e.ID, f.author,
		map[string]any{"type": "post", "slug": e.Slug, "lang": "en", "title": e.Title, "body": blocks})
	if status != http.StatusOK {
		t.Fatalf("save body: %d %s", status, raw)
	}
}

func (f reviewFixture) threadRows(t *testing.T) (threads, comments int) {
	t.Helper()
	if err := f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM review_threads), (SELECT count(*) FROM review_comments)`).
		Scan(&threads, &comments); err != nil {
		t.Fatal(err)
	}
	return threads, comments
}

func TestReviewThreads(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	f.setBody(t, e, textBlock("b1", "This is the first paragraph."), textBlock("b2", "Second."))
	if status, _, raw := f.review(t, http.MethodPost, reviewPath(e.ID, ""), f.author, map[string]any{"reviewer_id": f.editorID}); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}

	// Check 1.
	status, raw := apiRequest(t, f.app, http.MethodPost, reviewPath(e.ID, "/threads"), f.editor, map[string]any{
		"anchor": map[string]any{"block_id": "b1", "quote": "first paragraph", "start": 12, "end": 27},
		"body":   "Tighten this"})
	if status != http.StatusCreated {
		t.Fatalf("create thread: %d %s", status, raw)
	}
	created := decodeData[content.ReviewThread](t, raw)
	list := f.threads(t, e.ID, f.editor)
	if len(list) != 1 || list[0].ID != created.ID || list[0].State != content.ThreadOpen {
		t.Fatalf("threads = %+v, want the new thread open", list)
	}
	if n := list[0].CreatedByName; n == nil || *n != "Eve Editor" {
		t.Fatalf("created_by_name = %v, want Eve Editor", n)
	}
	if c := list[0].Comments; len(c) != 1 || c[0].Body != "Tighten this" || c[0].AuthorName == nil || *c[0].AuthorName != "Eve Editor" {
		t.Fatalf("comments = %+v, want Eve Editor's Tighten this", c)
	}

	// Check 2.
	threadPath := reviewPath(e.ID, "/threads/"+created.ID.String())
	if status, raw = apiRequest(t, f.app, http.MethodPost, threadPath+"/comments", f.author, map[string]any{"body": "Done"}); status != http.StatusCreated {
		t.Fatalf("reply: %d %s", status, raw)
	}
	if status, raw = apiRequest(t, f.app, http.MethodPost, threadPath+"/resolve", f.author, nil); status != http.StatusOK {
		t.Fatalf("resolve: %d %s", status, raw)
	}
	list = f.threads(t, e.ID, f.author)
	if len(list) != 1 || len(list[0].Comments) != 2 || list[0].State != content.ThreadResolved ||
		list[0].ResolvedBy == nil || *list[0].ResolvedBy != f.authorID {
		t.Fatalf("after reply and resolve: %+v, want two comments, resolved by the author", list)
	}
	if c := list[0].Comments; c[0].Body != "Tighten this" || c[1].Body != "Done" || c[1].AuthorID == nil || *c[1].AuthorID != f.authorID ||
		c[0].AuthorID == nil || *c[0].AuthorID != f.editorID {
		t.Fatalf("comments after reply = %+v, want the editor's comment then the author's reply", c)
	}
	if status, raw = apiRequest(t, f.app, http.MethodPost, threadPath+"/reopen", f.author, nil); status != http.StatusOK {
		t.Fatalf("reopen: %d %s", status, raw)
	}
	if got := f.threads(t, e.ID, f.author)[0]; got.State != content.ThreadOpen || got.ResolvedBy != nil {
		t.Fatalf("after reopen: state %q resolved_by %v, want open and nil", got.State, got.ResolvedBy)
	}
	missing := reviewPath(e.ID, "/threads/"+uuid.NewString())
	if status, raw = apiRequest(t, f.app, http.MethodPost, missing+"/resolve", f.author, nil); status != http.StatusNotFound {
		t.Fatalf("resolve unknown thread: %d %s, want 404", status, raw)
	}

	// Check 3.
	f.setBody(t, e, textBlock("b1", "This is the opening."), textBlock("b2", "Second."))
	if got := f.threads(t, e.ID, f.editor)[0].State; got != content.ThreadTextChanged {
		t.Fatalf("after changing b1: state %q, want text_changed", got)
	}
	f.setBody(t, e, textBlock("b2", "Second."))
	if got := f.threads(t, e.ID, f.editor)[0].State; got != content.ThreadOutdated {
		t.Fatalf("after deleting b1: state %q, want outdated", got)
	}

	// Check 4.
	if status, raw = apiRequest(t, f.app, http.MethodGet, reviewPath(e.ID, "/threads"), f.contributor, nil); status != http.StatusForbidden {
		t.Fatalf("contributor list: %d %s, want 403", status, raw)
	}
	for _, path := range []string{reviewPath(e.ID, "/threads"), threadPath + "/comments"} {
		status, raw = apiRequest(t, f.app, http.MethodPost, path, f.contributor, map[string]any{
			"anchor": map[string]any{"block_id": "b2", "quote": "Second", "start": 0, "end": 6}, "body": "Mine"})
		if status != http.StatusForbidden {
			t.Fatalf("contributor POST %s: %d %s, want 403", path, status, raw)
		}
	}

	// Check 5.
	threadsBefore, commentsBefore := f.threadRows(t)
	long := strings.Repeat("x", content.MaxReviewComment+1)
	for _, req := range []struct {
		path string
		body map[string]any
	}{
		{reviewPath(e.ID, "/threads"), map[string]any{"anchor": map[string]any{"block_id": "b2", "quote": "Second", "start": 0, "end": 6}, "body": long}},
		{threadPath + "/comments", map[string]any{"body": long}},
	} {
		status, raw = apiRequest(t, f.app, http.MethodPost, req.path, f.editor, req.body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"body"`) {
			t.Fatalf("5,001-character comment on %s: %d %s, want 422 on body", req.path, status, raw)
		}
	}
	if th, c := f.threadRows(t); th != threadsBefore || c != commentsBefore {
		t.Fatalf("rows after refused comments = %d threads, %d comments, want %d, %d", th, c, threadsBefore, commentsBefore)
	}

	// Check 6.
	if status, raw = apiRequest(t, f.app, http.MethodDelete, "/api/v1/admin/entries/"+e.ID.String(), f.editor, nil); status >= 300 {
		t.Fatalf("delete entry: %d %s", status, raw)
	}
	if th, c := f.threadRows(t); th != 0 || c != 0 {
		t.Fatalf("after deleting the entry: %d threads, %d comments, want none", th, c)
	}

	// Check 7.
	for _, r := range f.app.GetRoutes() {
		if strings.Contains(r.Path, "threads") && !strings.HasPrefix(r.Path, "/api/v1/admin/") {
			t.Errorf("public route %s %s serves review threads", r.Method, r.Path)
		}
	}
}

func TestReviewThreadLimits(t *testing.T) {
	f := newReviewFixture(t)
	e := f.draftPost(t, f.author)
	f.setBody(t, e, textBlock("b1", "Some text."))
	// Other tests count every thread row, so leave none behind.
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, e.ID); err != nil {
			t.Error(err)
		}
	})
	path := reviewPath(e.ID, "/threads")
	anchor := func(change map[string]any) map[string]any {
		a := map[string]any{"block_id": "b1", "quote": "Some", "start": 0, "end": 4}
		for k, v := range change {
			if v == nil {
				delete(a, k)
			} else {
				a[k] = v
			}
		}
		return map[string]any{"anchor": a, "body": "Note"}
	}

	// Missing offsets, offsets past the integer column and an overlong block
	// key are refused on their field, and nothing is stored.
	for _, tc := range []struct {
		name  string
		req   map[string]any
		field string
	}{
		{"no start", anchor(map[string]any{"start": nil}), "anchor.start"},
		{"no end", anchor(map[string]any{"end": nil}), "anchor.end"},
		{"end past int4", anchor(map[string]any{"end": int64(1) << 31}), "anchor.start"},
		{"start and end past int4", anchor(map[string]any{"start": int64(1) << 31, "end": int64(1) << 32}), "anchor.start"},
		{"long block_id", anchor(map[string]any{"block_id": strings.Repeat("k", content.MaxAnchorBlockID+1)}), "anchor.block_id"},
	} {
		status, raw := apiRequest(t, f.app, http.MethodPost, path, f.author, tc.req)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"`+tc.field+`"`) {
			t.Errorf("%s: %d %s, want 422 on %s", tc.name, status, raw, tc.field)
		}
	}
	var stored int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM review_threads WHERE entry_id = $1`, e.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("%d threads stored after refused anchors, want none", stored)
	}

	// The largest accepted values still store.
	status, raw := apiRequest(t, f.app, http.MethodPost, path, f.author,
		anchor(map[string]any{"block_id": strings.Repeat("k", content.MaxAnchorBlockID), "end": int64(1)<<31 - 1}))
	if status != http.StatusCreated {
		t.Fatalf("anchor at the limits: %d %s, want 201", status, raw)
	}

	// A thread lists only its newest MaxThreadComments comments, oldest first,
	// and counts them all.
	created := decodeData[content.ReviewThread](t, raw)
	total := content.MaxThreadComments + 5
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO review_comments (thread_id, author_id, body, created_at)
		SELECT $1, $2, 'reply ' || n, now() + n * interval '1 second' FROM generate_series(1, $3::int - 1) n`,
		created.ID, f.authorID, total); err != nil {
		t.Fatal(err)
	}
	var got content.ReviewThread
	for _, th := range f.threads(t, e.ID, f.author) {
		if th.ID == created.ID {
			got = th
		}
	}
	if got.CommentCount != total || len(got.Comments) != content.MaxThreadComments {
		t.Fatalf("listed %d of %d comments, want %d of %d", len(got.Comments), got.CommentCount, content.MaxThreadComments, total)
	}
	if first, last := got.Comments[0].Body, got.Comments[len(got.Comments)-1].Body; first != "reply 5" || last != fmt.Sprintf("reply %d", total-1) {
		t.Fatalf("comments run %q to %q, want reply 5 to reply %d", first, last, total-1)
	}
}
