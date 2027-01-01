package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func insertCommentEntry(t *testing.T, pool *pgxpool.Pool, lang, slug string) uuid.UUID {
	t.Helper()
	if lang != "en" {
		if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $1) ON CONFLICT (code) DO NOTHING`, lang); err != nil {
			t.Fatalf("insert language: %v", err)
		}
	}
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'post', $2, $3, $4, 'published', $2)`, id, slug, lang, uuid.New()); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

func insertComment(t *testing.T, pool *pgxpool.Pool, entryID uuid.UUID, state, email string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var mail any
	if email != "" {
		mail = strings.ToLower(strings.TrimSpace(email))
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, email, body, state)
		VALUES ($1, $2, 'A visitor', $3, 'Text', $4)`, id, entryID, mail, state); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	return id
}

func TestCommentRoutesCapabilities(t *testing.T) {
	app, pool := newApp(t)
	entryID := insertCommentEntry(t, pool, "en", "comment-caps")
	first := insertComment(t, pool, entryID, "pending", "one@example.com")
	second := insertComment(t, pool, entryID, "pending", "two@example.com")

	store := auth.NewStore(pool)
	author := issue(t, store, testdb.User(t, pool, "author"), auth.NewToken{Name: "author"})
	editor := issue(t, store, testdb.User(t, pool, "editor"), auth.NewToken{Name: "editor"})
	editorUser := testdb.User(t, pool, "editor")
	withoutScope := issue(t, store, editorUser, auth.NewToken{Name: "without", Scopes: []string{string(auth.CapEntriesRead)}})
	withScope := issue(t, store, editorUser, auth.NewToken{Name: "with", Scopes: []string{string(auth.CapCommentsModerate)}})

	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/admin/comments", ""},
		{http.MethodGet, "/api/v1/admin/comments/" + first.String(), ""},
		{http.MethodPatch, "/api/v1/admin/comments/" + first.String(), `{"state":"approved","version":1}`},
		{http.MethodPost, "/api/v1/admin/comments/bulk", fmt.Sprintf(`{"items":[{"id":%q,"version":1}],"state":"spam"}`, second.String())},
		{http.MethodPost, "/api/v1/admin/comments/delete-by-email", `{"email":"nobody@example.com"}`},
	}
	for _, route := range routes {
		for who, token := range map[string]string{"author": author, "token without comments:moderate": withoutScope} {
			if status, raw := request(t, app, route.method, route.path, token, route.body); status != http.StatusForbidden {
				t.Errorf("%s: %s %s = %d %s, want 403", who, route.method, route.path, status, raw)
			}
		}
	}

	for _, route := range routes[:2] {
		for who, token := range map[string]string{"editor": editor, "token with comments:moderate": withScope} {
			if status, raw := request(t, app, route.method, route.path, token, route.body); status != http.StatusOK {
				t.Errorf("%s: %s %s = %d %s, want 200", who, route.method, route.path, status, raw)
			}
		}
	}
	if status, raw := request(t, app, http.MethodPatch, routes[2].path, editor, routes[2].body); status != http.StatusOK {
		t.Fatalf("editor PATCH = %d %s, want 200", status, raw)
	}
	if status, raw := request(t, app, http.MethodPost, routes[3].path, withScope, routes[3].body); status != http.StatusOK {
		t.Fatalf("scoped token POST bulk = %d %s, want 200", status, raw)
	}
	if status, raw := request(t, app, http.MethodPost, routes[4].path, editor, routes[4].body); status != http.StatusOK {
		t.Fatalf("editor POST delete-by-email = %d %s, want 200", status, raw)
	}
}

func TestCommentsHideAnUnpublishedEntryTheCallerMayNotOpen(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	saveRole(t, admin, `{"label":"Moderates","capabilities":["entries:edit_own","comments:moderate"]}`)
	moderator := testdb.User(t, pool, "moderates")
	entryID := insertCommentEntry(t, pool, "en", "secret-address")
	comment := insertComment(t, pool, entryID, "pending", "one@example.com")
	setEntry := func(status string, author uuid.UUID) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = $2, author_id = $3 WHERE id = $1`, entryID, status, author); err != nil {
			t.Fatal(err)
		}
	}
	version := 0
	entryOf := func(token string) map[string]map[string]any {
		t.Helper()
		version++
		out := map[string]map[string]any{}
		for route, call := range map[string]struct{ method, path, body string }{
			"list":   {http.MethodGet, "/api/v1/admin/comments", ""},
			"detail": {http.MethodGet, "/api/v1/admin/comments/" + comment.String(), ""},
			"patch":  {http.MethodPatch, "/api/v1/admin/comments/" + comment.String(), fmt.Sprintf(`{"state":"pending","version":%d}`, version)},
		} {
			status, raw := request(t, app, call.method, call.path, token, call.body)
			if status != http.StatusOK {
				t.Fatalf("%s = %d %s, want 200", route, status, raw)
			}
			type row struct {
				Entry map[string]any `json:"entry"`
			}
			if route == "list" {
				rows := decodeData[[]row](t, raw)
				if len(rows) != 1 {
					t.Fatalf("list = %s, want one comment", raw)
				}
				out[route] = rows[0].Entry
				continue
			}
			out[route] = decodeData[row](t, raw).Entry
		}
		return out
	}

	role := tokenForUser(t, store, moderator, nil)
	scoped := tokenForUser(t, store, testdb.User(t, pool, "editor"), []string{string(auth.CapCommentsModerate)})
	colleague := testdb.User(t, pool, "author")
	hidden := fmt.Sprint(map[string]any{"id": entryID.String(), "lang": "en", "restricted": true})
	for _, status := range []string{"draft", "trash"} {
		setEntry(status, colleague)
		for who, token := range map[string]string{"custom role": role, "token with only comments:moderate": scoped} {
			for route, entry := range entryOf(token) {
				if fmt.Sprint(entry) != hidden {
					t.Errorf("%s, %s of a comment on a colleague's %s: entry = %v, want %s", who, route, status, entry, hidden)
				}
			}
		}
	}
	expectShown := func(who, token string) {
		t.Helper()
		for route, entry := range entryOf(token) {
			if entry["title"] != "secret-address" || entry["slug"] != "secret-address" || entry["restricted"] != nil {
				t.Errorf("%s, %s: entry = %v, want it with its title", who, route, entry)
			}
		}
	}
	expectShown("administrator on a trashed entry", adminToken)
	setEntry("draft", moderator)
	expectShown("custom role on their own draft", role)
	setEntry("published", colleague)
	expectShown("custom role on a published entry", role)
	expectShown("token on a published entry", scoped)
}

func TestCommentListFiltersAndEmailVisibility(t *testing.T) {
	app, pool := newApp(t)
	en := insertCommentEntry(t, pool, "en", "comment-list-en")
	fr := insertCommentEntry(t, pool, "fr", "comment-list-fr")
	match := insertComment(t, pool, en, "approved", " Person@Example.com ")
	insertComment(t, pool, en, "pending", "person@example.com")
	insertComment(t, pool, fr, "approved", "person@example.com")
	insertComment(t, pool, en, "approved", "other@example.com")

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/comments?state=approved&lang=en&email="+url.QueryEscape("person@example.com"), adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("list = %d %s, want 200", status, raw)
	}
	var page struct {
		Data  []map[string]any `json:"data"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if page.Total != 1 || len(page.Data) != 1 || page.Data[0]["id"] != match.String() {
		t.Fatalf("filtered list total %d rows %v, want only %s", page.Total, page.Data, match)
	}
	if page.Data[0]["email"] != "person@example.com" {
		t.Fatalf("moderation list email = %v, want the exact normalized address", page.Data[0]["email"])
	}
	if _, ok := page.Data[0]["entry"].(map[string]any); !ok {
		t.Fatalf("comment lacks its entry: %v", page.Data[0])
	}
}

func TestDeleteByEmailAuditRowKeepsNoAddress(t *testing.T) {
	app, pool := newApp(t)
	en := insertCommentEntry(t, pool, "en", "comment-delete-audit-en")
	fr := insertCommentEntry(t, pool, "fr", "comment-delete-audit-fr")
	address := "erase-me@example.com"
	insertComment(t, pool, en, "pending", address)
	insertComment(t, pool, en, "approved", address)
	insertComment(t, pool, en, "spam", address)
	insertComment(t, pool, fr, "trash", address)
	insertComment(t, pool, fr, "trash", "keep@example.com")

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/comments/delete-by-email", adminToken, `{"email":"`+address+`"}`)
	if status != http.StatusOK {
		t.Fatalf("delete-by-email = %d %s, want 200", status, raw)
	}
	var answer struct {
		Data struct {
			Deleted int `json:"deleted"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Data.Deleted != 4 {
		t.Fatalf("delete answer %s, decode %v, want deleted 4", raw, err)
	}

	var rowJSON string
	var changes int
	if err := pool.QueryRow(t.Context(), `SELECT row_to_json(a)::text, a.changes FROM audit_log a WHERE action = 'comments.delete_by_email'`).Scan(&rowJSON, &changes); err != nil {
		t.Fatalf("read audit row: %v", err)
	}
	if strings.Contains(rowJSON, address) {
		t.Fatalf("audit row contains the address: %s", rowJSON)
	}
	if changes != 4 {
		t.Fatalf("audit row changes = %d, want 4", changes)
	}
	var remaining, kept int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments WHERE email = $1`, address).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("remaining comments with the address = %d, want 0", remaining)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments WHERE email = 'keep@example.com'`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Fatalf("unrelated comments kept = %d, want 1", kept)
	}
}

func TestCommentPatchWithAnOldVersionAnswers409(t *testing.T) {
	app, pool := newApp(t)
	entryID := insertCommentEntry(t, pool, "en", "comment-stale")
	id := insertComment(t, pool, entryID, "pending", "stale@example.com")

	status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/comments/"+id.String(), adminToken, `{"state":"approved","version":99}`)
	if status != http.StatusConflict {
		t.Fatalf("stale PATCH = %d %s, want 409", status, raw)
	}
	if !strings.Contains(string(raw), `"code":"conflict"`) {
		t.Fatalf("stale PATCH answer = %s, want a conflict problem", raw)
	}
	var state string
	if err := pool.QueryRow(t.Context(), `SELECT state FROM comments WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "pending" {
		t.Fatalf("state after a stale PATCH = %q, want pending", state)
	}
}

func TestCommentWritesAreAuditedWithoutCommentText(t *testing.T) {
	app, pool := newApp(t)
	entryID := insertCommentEntry(t, pool, "en", "comment-write-audit")
	first := insertComment(t, pool, entryID, "pending", "first@example.com")
	second := insertComment(t, pool, entryID, "pending", "second@example.com")
	secretName := "Audit commenter name"
	secretBody := "Audit comment body secret"
	secretEmail := "audit-secret@example.com"
	third := insertComment(t, pool, entryID, "approved", secretEmail)
	if _, err := pool.Exec(t.Context(), `UPDATE comments SET name = $2, body = $3 WHERE id = ANY($1)`, []uuid.UUID{first, second, third}, secretName, secretBody); err != nil {
		t.Fatal(err)
	}

	if status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/comments/"+first.String(), adminToken, `{"state":"approved","version":1}`); status != http.StatusOK {
		t.Fatalf("PATCH = %d %s, want 200", status, raw)
	}
	bulk := fmt.Sprintf(`{"items":[{"id":%q,"version":1}],"state":"spam"}`, second.String())
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/comments/bulk", adminToken, bulk); status != http.StatusOK {
		t.Fatalf("bulk = %d %s, want 200", status, raw)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/comments/delete-by-email", adminToken, `{"email":"`+secretEmail+`"}`); status != http.StatusOK {
		t.Fatalf("delete-by-email = %d %s, want 200", status, raw)
	}

	rows, err := pool.Query(t.Context(), `SELECT action, row_to_json(a)::text FROM audit_log a
		WHERE action IN ('comments.moderate', 'comments.bulk', 'comments.delete_by_email')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	all := ""
	for rows.Next() {
		var action, rowJSON string
		if err := rows.Scan(&action, &rowJSON); err != nil {
			t.Fatal(err)
		}
		seen[action] = true
		all += rowJSON
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"comments.moderate", "comments.bulk", "comments.delete_by_email"} {
		if !seen[action] {
			t.Errorf("audit log lacks %s", action)
		}
	}
	for _, secret := range []string{secretName, secretBody, secretEmail, "first@example.com", "second@example.com"} {
		if strings.Contains(all, secret) {
			t.Errorf("audit rows contain %q: %s", secret, all)
		}
	}
}

func TestCommentEmailFilterStaysOutOfTheRequestLog(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	app, pool := newApp(t, func(d *httpapi.Deps) { d.LogRequests = logging.RequestLogAll })
	entryID := insertCommentEntry(t, pool, "en", "comment-log-privacy")
	secret := "query-secret@example.com"
	insertComment(t, pool, entryID, "pending", secret)

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/comments?email="+url.QueryEscape(secret), adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("email-filtered list = %d %s, want 200", status, raw)
	}
	if !strings.Contains(logs.String(), "/api/v1/admin/comments") {
		t.Fatalf("the request was not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "query-secret%40example.com") {
		t.Fatalf("request log contains the email filter: %s", logs.String())
	}
}

func TestCommentSettingsAnswer422ForATypeWithoutPublicPages(t *testing.T) {
	post := model.Type{Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "newspaper", URLPattern: "/blog/{slug}", ListColumns: []string{"title"}}
	note := post
	note.Key = "event"
	note.Label = "Events"
	note.Singular = "event"
	note.Plural = "events"
	note.URLPattern = ""
	m, err := model.New(post, note)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) { d.Settings.WithModel(m) })

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/settings", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("settings get = %d %s, want 200", status, raw)
	}
	var settingsAnswer struct {
		Data struct {
			Comments struct {
				Enabled      bool     `json:"enabled"`
				Types        []string `json:"types"`
				BlockedWords []string `json:"blocked_words"`
			} `json:"comments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &settingsAnswer); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	comments := settingsAnswer.Data.Comments
	if comments.Enabled || len(comments.Types) != 0 || len(comments.BlockedWords) != 0 {
		t.Fatalf("default comments settings = %+v, want off with empty types and blocked words", comments)
	}

	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"comments":{"enabled":true,"types":["event"],"blocked_words":[]}}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"comments.types"`) {
		t.Fatalf("type without public pages = %d %s, want 422 naming comments.types", status, raw)
	}

	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"comments":{"enabled":true,"types":["post"],"blocked_words":["spam word"]}}`)
	if status != http.StatusOK {
		t.Fatalf("valid comments settings = %d %s, want 200", status, raw)
	}
	for body, field := range map[string]string{
		`{"types":["post"],"blocked_words":[]}`:                  "comments.enabled",
		`{"enabled":true,"blocked_words":[]}`:                    "comments.types",
		`{"enabled":true,"types":["post"]}`:                      "comments.blocked_words",
		`{"enabled":true,"types":["post"],"blocked_words":null}`: "comments.blocked_words",
	} {
		status, raw = request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"comments":`+body+`}`)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+field+`"`) {
			t.Errorf("incomplete settings %s = %d %s, want 422 naming %s", body, status, raw, field)
		}
	}
	if _, raw = request(t, app, http.MethodGet, "/api/v1/admin/settings", adminToken, ""); !strings.Contains(string(raw), `"blocked_words":["spam word"]`) {
		t.Errorf("settings after the refused saves = %s, want the blocked word kept", raw)
	}
	status, raw = request(t, app, http.MethodGet, "/api/public/v1/settings", "", "")
	if status != http.StatusOK {
		t.Fatalf("public settings = %d %s, want 200", status, raw)
	}
	var publicAnswer struct {
		Data struct {
			Comments map[string]any `json:"comments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &publicAnswer); err != nil {
		t.Fatalf("decode public settings: %v", err)
	}
	publicComments := publicAnswer.Data.Comments
	if publicComments["enabled"] != true || fmt.Sprint(publicComments["types"]) != "[post]" {
		t.Fatalf("public comments settings = %v, want enabled and types", publicComments)
	}
	if _, ok := publicComments["blocked_words"]; ok {
		t.Fatalf("public comments settings expose blocked_words: %v", publicComments)
	}
}
