package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestHomeCountsAssignmentsAndPublishWindow(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	store := content.NewStore(pool, &testdb.Notifier{})
	user := func(role auth.Role) (auth.User, string) {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", string(role), role)
		if err != nil {
			t.Fatal(err)
		}
		token, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		return u, token
	}
	writer, writerToken := user(auth.RoleAuthor)
	editor, editorToken := user(auth.RoleEditor)
	_, otherToken := user(auth.RoleEditor)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	create := func(by auth.User, slug string, body string) content.Entry {
		t.Helper()
		in := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Title " + slug}
		if body != "" {
			in.Body = json.RawMessage(body)
		}
		e, err := store.Create(ctx, in, &by)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	now := time.Now().UTC()
	monday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -(int(now.Weekday())+6)%7)
	sunday := monday.AddDate(0, 0, 7).Add(-time.Second)

	mediaID := uuid.New()
	key := now.Format("2006/01/") + mediaID.String() + ".png"
	exec(`INSERT INTO media (id, storage_key, filename, mime, size, sha256, alt) VALUES ($1, $2, 'harbour.png', 'image/png', 1, $3, '')`,
		mediaID, key, mediaID.String())

	overdue := create(writer, "overdue", "")
	exec(`INSERT INTO entry_assignments (entry_id, editor_id, due_at) VALUES ($1, $2, now() - interval '1 day')`, overdue.ID, editor.ID)
	withImage := create(editor, "with-image", `[{"_type":"image","src":"/media/`+key+`","alt":"","width":1,"height":1}]`)
	create(editor, "plain", "")
	scheduled := create(editor, "scheduled", "")
	exec(`UPDATE entries SET status = 'scheduled', publish_at = $2 WHERE id = $1`, scheduled.ID, monday.AddDate(0, 0, 2))
	changed := create(editor, "changed", "")
	exec(`UPDATE entries SET status = 'published', published_at = now() - interval '30 days' WHERE id = $1`, changed.ID)
	exec(`INSERT INTO entry_drafts (entry_id, type, slug, lang, title, publish_at) VALUES ($1, 'post', 'changed', 'en', 'New title', $2)`,
		changed.ID, monday.AddDate(0, 0, 4))
	for _, slug := range []string{"fresh-a", "fresh-b"} {
		e := create(editor, slug, "")
		exec(`UPDATE entries SET status = 'published', published_at = $2 WHERE id = $1`, e.ID, now)
	}

	counts := func(token string) content.PipelineCounts {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/counts?lang=en", token, nil)
		if status != http.StatusOK {
			t.Fatalf("counts: %d %s", status, raw)
		}
		return decodeData[content.PipelineCounts](t, raw)
	}
	if got, want := counts(editorToken), (content.PipelineCounts{Lang: "en", Drafts: 3, Overdue: 1, Scheduled: 2, PublishedThisWeek: 2}); got != want {
		t.Errorf("editor counts = %+v, want %+v", got, want)
	}
	if got, want := counts(writerToken), (content.PipelineCounts{Lang: "en", Drafts: 1, Overdue: 1}); got != want {
		t.Errorf("author counts = %+v, want only their own: %+v", got, want)
	}

	assignments := func(token string) content.MyAssignments {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/me/assignments", token, nil)
		if status != http.StatusOK {
			t.Fatalf("assignments: %d %s", status, raw)
		}
		return decodeData[content.MyAssignments](t, raw)
	}
	mine := assignments(editorToken)
	if len(mine.OverdueDrafts) != 1 || mine.OverdueDrafts[0].ID != overdue.ID {
		t.Errorf("editor overdue_drafts = %+v, want the overdue draft", mine.OverdueDrafts)
	}
	wantAlt := content.MissingAltItem{MediaID: mediaID, Filename: "harbour.png", URL: "/media/" + key, EntryID: withImage.ID,
		EntryTitle: withImage.Title, EntryLang: "en"}
	if mine.MissingAlt.Count != 1 || len(mine.MissingAlt.Items) != 1 || mine.MissingAlt.Items[0] != wantAlt {
		t.Errorf("editor missing_alt = %+v, want %+v", mine.MissingAlt, wantAlt)
	}
	if other := assignments(otherToken); len(other.OverdueDrafts) != 0 || other.MissingAlt.Count != 0 {
		t.Errorf("other user's assignments = %+v, want none", other)
	}
	// Without entries:edit_any the editor gets the entry list's rule: only
	// entries they wrote, so the writer's overdue draft drops out. Without
	// media:upload, missing alt text names no files.
	scoped := func(caps ...auth.Capability) string {
		t.Helper()
		scopes := make([]string, len(caps))
		for i, c := range caps {
			scopes[i] = string(c)
		}
		token, _, err := authStore.IssueToken(ctx, editor.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: scopes})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	if got := assignments(scoped(auth.CapEntriesRead, auth.CapMediaUpload)); len(got.OverdueDrafts) != 0 ||
		got.MissingAlt.Count != 1 || len(got.MissingAlt.Items) != 1 || got.MissingAlt.Items[0] != wantAlt {
		t.Errorf("entries:read+media:upload assignments = %+v, want no overdue draft and their own missing alt", got)
	}
	if got := assignments(scoped(auth.CapEntriesRead)); len(got.OverdueDrafts) != 0 || got.MissingAlt.Count != 0 ||
		len(got.MissingAlt.Items) != 0 {
		t.Errorf("entries:read assignments = %+v, want none", got)
	}

	// Outside the window, so neither list shows it.
	later := create(editor, "later", "")
	exec(`UPDATE entries SET status = 'scheduled', publish_at = $2 WHERE id = $1`, later.ID, sunday.Add(time.Hour))
	window := func(from, to time.Time) (int, []byte) {
		t.Helper()
		q := url.Values{"publish_from": {from.Format(time.RFC3339)}, "publish_to": {to.Format(time.RFC3339)}}
		return apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?"+q.Encode(), editorToken, nil)
	}
	status, raw := window(monday, sunday)
	if status != http.StatusOK {
		t.Fatalf("window: %d %s", status, raw)
	}
	var page struct {
		Data []content.Entry `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Data {
		got = append(got, e.Slug+":"+e.ScheduledKind)
	}
	slices.Sort(got)
	if want := []string{"changed:change", "scheduled:new"}; !slices.Equal(got, want) {
		t.Errorf("window = %v, want %v", got, want)
	}

	for _, tt := range []struct {
		name     string
		from, to time.Time
		field    string
	}{
		{"63 days", monday, monday.AddDate(0, 0, 63), "publish_to"},
		{"from after to", sunday, monday, "publish_from"},
	} {
		status, raw := window(tt.from, tt.to)
		var problem struct {
			Errors []struct {
				Field string `json:"field"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(raw, &problem) // the check below reports a bad body
		if status != http.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != tt.field {
			t.Errorf("%s: %d %s, want 422 on %s", tt.name, status, raw, tt.field)
		}
	}
}
