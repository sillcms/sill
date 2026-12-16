package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

type homeBearerTransport struct{ token string }

func (t homeBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(clone)
}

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
	if got, want := counts(editorToken), (content.PipelineCounts{Lang: "en", Drafts: 3, Overdue: 1, Scheduled: 2, PublishedThisWeek: 2, ByAgent: map[string]int64{}}); !reflect.DeepEqual(got, want) {
		t.Errorf("editor counts = %+v, want %+v", got, want)
	}
	if got, want := counts(writerToken), (content.PipelineCounts{Lang: "en", Drafts: 1, Overdue: 1, ByAgent: map[string]int64{}}); !reflect.DeepEqual(got, want) {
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

func TestHomeReviewCountsAndWaiting(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	store := content.NewStore(pool, &testdb.Notifier{})
	writer, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	writerToken, _, err := authStore.CreateToken(ctx, writer.ID, "writer reads", nil)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "editor reads", nil)
	if err != nil {
		t.Fatal(err)
	}
	create := func(slug string, by *auth.User) content.Entry {
		t.Helper()
		e, err := store.Create(ctx, content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Title " + slug}, by)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	submit := func(e content.Entry, reviewer *uuid.UUID, by *auth.User) {
		t.Helper()
		if _, err := store.SubmitForReview(ctx, e.ID, content.ReviewInput{ReviewerID: reviewer}, by); err != nil {
			t.Fatalf("submit %s: %v", e.Slug, err)
		}
	}

	changes := create("home-review-changes", &writer)
	waiting := create("home-review-waiting", &writer)
	submit(changes, &editor.ID, &writer)
	submit(waiting, &editor.ID, &writer)
	if _, err := store.RequestChanges(ctx, changes.ID, "Fix the intro", &editor); err != nil {
		t.Fatalf("request changes: %v", err)
	}

	counts := func(token string) content.PipelineCounts {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/counts?lang=en", token, nil)
		if status != http.StatusOK {
			t.Fatalf("counts: %d %s", status, raw)
		}
		return decodeData[content.PipelineCounts](t, raw)
	}
	assignments := func(token string) content.MyAssignments {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/me/assignments", token, nil)
		if status != http.StatusOK {
			t.Fatalf("assignments: %d %s", status, raw)
		}
		return decodeData[content.MyAssignments](t, raw)
	}

	got := counts(editorToken)
	if got.InReview != 1 || got.ChangesRequested != 1 {
		t.Errorf("editor review counts = in_review %d changes_requested %d, want 1 and 1", got.InReview, got.ChangesRequested)
	}
	mine := assignments(editorToken)
	if len(mine.ReviewsWaiting) != 1 || mine.ReviewsWaiting[0].ID != waiting.ID {
		t.Fatalf("reviews_waiting = %+v, want only %s", mine.ReviewsWaiting, waiting.ID)
	}

	other := create("home-review-other", &editor)
	submit(other, nil, &editor)
	if got := counts(writerToken); got.InReview != 1 || got.ChangesRequested != 1 {
		t.Errorf("author review counts = in_review %d changes_requested %d, want only their own 1 and 1", got.InReview, got.ChangesRequested)
	}
	if got := counts(editorToken); got.InReview != 2 || got.ChangesRequested != 1 {
		t.Errorf("editor review counts after another entry = in_review %d changes_requested %d, want 2 and 1", got.InReview, got.ChangesRequested)
	}

	termsVersion := 0
	if _, err := store.ApproveReview(ctx, waiting.ID, waiting.Version, &termsVersion, &editor); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if mine := assignments(editorToken); len(mine.ReviewsWaiting) != 0 {
		t.Errorf("reviews_waiting after approval = %+v, want none", mine.ReviewsWaiting)
	}
}

func TestHomeCountsDraftsByAgent(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	store := content.NewStore(pool, &testdb.Notifier{})
	writer, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	agentToken, _, err := authStore.CreateToken(ctx, writer.ID, "Claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "editor reads", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.Create(ctx, content.Input{Type: "post", Slug: "home-person-draft", Lang: "en", Title: "Person draft"}, &writer); err != nil {
		t.Fatalf("create admin draft: %v", err)
	}
	mcpServer := httptest.NewServer(adaptor.FiberApp(app))
	t.Cleanup(mcpServer.Close)
	agentDraft := callCreateEntryMCP(t, mcpServer.URL+"/mcp", agentToken, "home-agent-draft")
	editorAgent := editor
	editorAgent.Agent = "Zed"
	if _, err := store.Create(ctx, content.Input{Type: "post", Slug: "home-zed-draft", Lang: "en", Title: "Zed draft"}, &editorAgent); err != nil {
		t.Fatalf("create second agent draft: %v", err)
	}

	counts := func(token string) content.PipelineCounts {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/counts?lang=en", token, nil)
		if status != http.StatusOK {
			t.Fatalf("counts: %d %s", status, raw)
		}
		return decodeData[content.PipelineCounts](t, raw)
	}
	all := counts(editorToken)
	if len(all.ByAgent) != 2 || all.ByAgent["Claude"] != 1 || all.ByAgent["Zed"] != 1 {
		t.Errorf("editor by_agent = %+v, want Claude 1 and Zed 1 only", all.ByAgent)
	}
	own := counts(agentToken)
	if len(own.ByAgent) != 1 || own.ByAgent["Claude"] != 1 {
		t.Errorf("author by_agent = %+v, want only Claude 1", own.ByAgent)
	}

	if _, err := store.Update(ctx, agentDraft.ID, content.Input{Type: "post", Slug: agentDraft.Slug, Lang: "en", Title: "Admin edit"}, &writer); err != nil {
		t.Fatalf("save agent draft as a person: %v", err)
	}
	if got := counts(editorToken); len(got.ByAgent) != 1 || got.ByAgent["Zed"] != 1 {
		t.Errorf("editor by_agent after an admin save = %+v, want only Zed 1", got.ByAgent)
	}
}

func callCreateEntryMCP(t *testing.T, endpoint, token, slug string) content.Entry {
	t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           &http.Client{Transport: homeBearerTransport{token: token}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "home-test", Version: "v0"}, nil)
	session, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "create_entry",
		Arguments: map[string]any{"type": "post", "slug": slug, "lang": "en", "title": "Agent draft"},
	})
	if err != nil {
		t.Fatalf("call create_entry: %v", err)
	}
	if result.IsError {
		raw, _ := json.Marshal(result.Content)
		t.Fatalf("create_entry failed: %s", raw)
	}
	if len(result.Content) != 1 {
		t.Fatalf("create_entry content count = %d, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("create_entry content type = %T, want TextContent", result.Content[0])
	}
	var envelope struct {
		Data content.Entry `json:"data"`
	}
	if err := json.Unmarshal([]byte(text.Text), &envelope); err != nil {
		t.Fatalf("decode create_entry output: %v", err)
	}
	return envelope.Data
}
