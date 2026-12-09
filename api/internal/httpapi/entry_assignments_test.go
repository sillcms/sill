package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestEntryAssignmentsShowInListAndFilter(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	writer := testdb.User(t, pool, "editor")
	reviewer := testdb.User(t, pool, "editor")
	for id, name := range map[uuid.UUID]string{writer: "Wren Writer", reviewer: "Ada Reviewer"} {
		if _, err := pool.Exec(t.Context(), `UPDATE users SET name = $2 WHERE id = $1`, id, name); err != nil {
			t.Fatal(err)
		}
	}
	assigned := publishedPage(t, app, editor, "assigned-"+uuid.NewString()[:8], "Assigned")
	other := publishedPage(t, app, editor, "other-"+uuid.NewString()[:8], "Other")
	assignees := "/api/v1/admin/entries/" + assigned.ID.String() + "/assignees"
	due := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)

	status, raw := apiRequest(t, app, http.MethodPut, assignees, editor,
		map[string]any{"editor_id": writer, "reviewer_id": reviewer, "due_at": due})
	if status != http.StatusOK {
		t.Fatalf("assign: %d %s", status, raw)
	}
	a := decodeData[content.Assignment](t, raw)
	if a.EditorID == nil || *a.EditorID != writer || a.ReviewerID == nil || *a.ReviewerID != reviewer || a.DueAt == nil || !a.DueAt.Equal(due) {
		t.Fatalf("assignment = %+v", a)
	}
	if a.EditorName == nil || *a.EditorName != "Wren Writer" || a.ReviewerName == nil || *a.ReviewerName != "Ada Reviewer" {
		t.Fatalf("assignment names = %v, %v", a.EditorName, a.ReviewerName)
	}

	list := func(query string) []content.Entry {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?limit=100"+query, editor, nil)
		if status != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, status, raw)
		}
		return decodeData[[]content.Entry](t, raw)
	}
	find := func(entries []content.Entry, id uuid.UUID) (content.Entry, bool) {
		for _, e := range entries {
			if e.ID == id {
				return e, true
			}
		}
		return content.Entry{}, false
	}

	all := list("")
	got, ok := find(all, assigned.ID)
	if !ok || got.EditorID == nil || *got.EditorID != writer || got.ReviewerID == nil || *got.ReviewerID != reviewer ||
		got.DueAt == nil || !got.DueAt.Equal(due) {
		t.Fatalf("listed assigned entry = %+v", got)
	}
	if got.EditorName == nil || *got.EditorName != "Wren Writer" || got.ReviewerName == nil || *got.ReviewerName != "Ada Reviewer" {
		t.Fatalf("listed names = %v, %v", got.EditorName, got.ReviewerName)
	}
	if got, ok := find(all, other.ID); !ok || got.EditorID != nil || got.ReviewerID != nil || got.DueAt != nil {
		t.Fatalf("listed unassigned entry = %+v", got)
	}
	for _, person := range []uuid.UUID{writer, reviewer} {
		filtered := list("&assignee=" + person.String())
		if len(filtered) != 1 || filtered[0].ID != assigned.ID {
			t.Fatalf("assignee %s lists %d entries, want only %s", person, len(filtered), assigned.ID)
		}
	}

	status, raw = apiRequest(t, app, http.MethodDelete, assignees+"/"+reviewer.String(), editor, nil)
	if status != http.StatusOK {
		t.Fatalf("remove reviewer: %d %s", status, raw)
	}
	if a := decodeData[content.Assignment](t, raw); a.ReviewerID != nil || a.EditorID == nil || *a.EditorID != writer {
		t.Fatalf("after removing reviewer = %+v", a)
	}
	if filtered := list("&assignee=" + reviewer.String()); len(filtered) != 0 {
		t.Fatalf("removed reviewer still lists %d entries", len(filtered))
	}
	if status, raw = apiRequest(t, app, http.MethodDelete, assignees+"/"+reviewer.String(), editor, nil); status != http.StatusNotFound {
		t.Fatalf("remove again: %d %s, want 404", status, raw)
	}
}

func TestEntryAssignmentRejectsUnknownUserAndOtherAuthors(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	e := publishedPage(t, app, editor, "guarded-"+uuid.NewString()[:8], "Guarded")
	assignees := "/api/v1/admin/entries/" + e.ID.String() + "/assignees"

	if status, raw := apiRequest(t, app, http.MethodPut, assignees, editor, map[string]any{"reviewer_id": uuid.New()}); status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown reviewer: %d %s, want 422", status, raw)
	}
	otherAuthor := testdb.User(t, pool, "author")
	status, raw := apiRequest(t, app, http.MethodPut, assignees, editor, map[string]any{"reviewer_id": otherAuthor})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "reviewer_id") {
		t.Fatalf("author as reviewer of another's post: %d %s, want 422 on reviewer_id", status, raw)
	}
	var stored int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_assignments WHERE entry_id = $1`, e.ID).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("rejected assignment stored %d rows (err %v)", stored, err)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, assignees, author, map[string]any{}); status != http.StatusForbidden {
		t.Fatalf("author on another's entry: %d %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+uuid.NewString()+"/assignees", editor, map[string]any{}); status != http.StatusNotFound {
		t.Fatalf("unknown entry: %d %s, want 404", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?assignee=nope", editor, nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("bad assignee filter: %d %s, want 422", status, raw)
	}
}
