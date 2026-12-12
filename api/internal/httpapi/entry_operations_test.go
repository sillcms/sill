package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

type opsCaller struct {
	id    uuid.UUID
	token string
}

func opsUser(t *testing.T, pool *pgxpool.Pool, role string) opsCaller {
	t.Helper()
	id := testdb.User(t, pool, role)
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), id, "ops", nil)
	if err != nil {
		t.Fatalf("create %s token: %v", role, err)
	}
	return opsCaller{id: id, token: token}
}

func opsJSON(t *testing.T, app *fiber.App, method, path, token string, body any) (int, []byte) {
	t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	return request(t, app, method, path, token, raw)
}

// opsEntry creates a post as c and returns its id.
func opsEntry(t *testing.T, app *fiber.App, c opsCaller, slug string, extra map[string]any) uuid.UUID {
	t.Helper()
	body := map[string]any{"type": "post", "slug": slug, "lang": "en", "title": "Hello",
		"body": []any{map[string]any{"_type": "block", "_key": "a", "style": "normal",
			"children": []any{map[string]any{"_type": "span", "_key": "b", "text": "Live body"}}}}}
	for k, v := range extra {
		body[k] = v
	}
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries", c.token, body)
	if status != fiber.StatusCreated {
		t.Fatalf("create %s = %d %s", slug, status, raw)
	}
	var out struct{ Data content.Entry }
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Data.ID
}

func opsTerm(t *testing.T, pool *pgxpool.Pool, lang, slug string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $1) ON CONFLICT DO NOTHING`, lang); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, $3, $3, $4)`, id, lang, slug, uuid.New()); err != nil {
		t.Fatal(err)
	}
	return id
}

func entryTermIDs(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) []uuid.UUID {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT term_id FROM entry_terms WHERE entry_id = $1 ORDER BY term_id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var termID uuid.UUID
		if err := rows.Scan(&termID); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, termID)
	}
	return ids
}

func TestDuplicateEntry(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	writer := opsUser(t, pool, "author")
	cover := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
		VALUES ($1, $2, 'c.png', 'image/png', 1, '')`, cover, "cover/"+cover.String()+".png"); err != nil {
		t.Fatal(err)
	}
	src := opsEntry(t, app, writer, "hello", map[string]any{"cover_media_id": cover, "excerpt": "Short"})
	tags := []uuid.UUID{opsTerm(t, pool, "en", "one"), opsTerm(t, pool, "en", "two")}
	slices.SortFunc(tags, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	for _, tag := range tags {
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, src, tag); err != nil {
			t.Fatal(err)
		}
	}

	for _, wantSlug := range []string{"hello-copy", "hello-copy-2", "hello-copy-3"} {
		status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", editor.token, nil)
		if status != fiber.StatusCreated {
			t.Fatalf("duplicate = %d %s, want 201", status, raw)
		}
		var got struct{ Data content.Entry }
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		e := got.Data
		if e.Slug != wantSlug || e.Title != "Hello (copy)" || e.Status != "draft" || e.Excerpt != "Short" {
			t.Fatalf("copy = slug %q title %q status %q excerpt %q, want %s, Hello (copy), draft, Short", e.Slug, e.Title, e.Status, e.Excerpt, wantSlug)
		}
		if e.CoverMediaID == nil || *e.CoverMediaID != cover {
			t.Fatalf("copy cover = %v, want %s", e.CoverMediaID, cover)
		}
		if e.AuthorID == nil || *e.AuthorID != editor.id {
			t.Fatalf("copy author = %v, want the caller %s", e.AuthorID, editor.id)
		}
		if got := entryTermIDs(t, pool, e.ID); !slices.Equal(got, tags) {
			t.Fatalf("copy terms = %v, want %v", got, tags)
		}
		var group uuid.UUID
		if err := pool.QueryRow(t.Context(), `SELECT translation_group FROM entries WHERE id = $1`, src).Scan(&group); err != nil {
			t.Fatal(err)
		}
		if e.TranslationGroup == group {
			t.Fatal("copy joined the source's translation group")
		}
	}

	t.Run("published entry copies its working draft", func(t *testing.T) {
		live := opsEntry(t, app, editor, "live", nil)
		if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+live.String()+"/status", editor.token,
			map[string]any{"status": "published"}); status != fiber.StatusOK {
			t.Fatalf("publish = %d %s", status, raw)
		}
		var version int
		if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, live).Scan(&version); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+live.String(),
			strings.NewReader(`{"type":"post","slug":"live","lang":"en","title":"Draft title","body":[]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+editor.token)
		req.Header.Set("If-Match", fmt.Sprintf("%q", fmt.Sprint(version)))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("save draft = %d", resp.StatusCode)
		}
		status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+live.String()+"/duplicate", editor.token, nil)
		if status != fiber.StatusCreated {
			t.Fatalf("duplicate = %d %s", status, raw)
		}
		var got struct{ Data content.Entry }
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Data.Title != "Draft title (copy)" || string(got.Data.Body) != "[]" {
			t.Fatalf("copy title %q body %s, want the draft's", got.Data.Title, got.Data.Body)
		}
	})

	t.Run("contributor cannot copy an entry they cannot read", func(t *testing.T) {
		contributor := opsUser(t, pool, "contributor")
		status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", contributor.token, nil)
		if status != fiber.StatusForbidden {
			t.Fatalf("duplicate = %d %s, want 403", status, raw)
		}
	})
}

type bulkResponse struct {
	Results []content.BulkResult `json:"results"`
}

func bulk(t *testing.T, app *fiber.App, token string, body map[string]any) (int, bulkResponse, []byte) {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/bulk", token, body)
	var out bulkResponse
	if status == fiber.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return status, out, raw
}

func TestBulkEntryActions(t *testing.T) {
	notifier := &testdb.Notifier{}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Store = content.NewStore(d.Pool, notifier) })
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	writer := opsUser(t, pool, "author")
	other := opsUser(t, pool, "author")

	statusOf := func(id uuid.UUID) (string, uuid.UUID) {
		var status string
		var author uuid.UUID
		if err := pool.QueryRow(t.Context(), `SELECT status, author_id FROM entries WHERE id = $1`, id).Scan(&status, &author); err != nil {
			t.Fatal(err)
		}
		return status, author
	}

	t.Run("editor publishes both, one deploy notice each", func(t *testing.T) {
		a := opsEntry(t, app, writer, "bulk-a", nil)
		b := opsEntry(t, app, other, "bulk-b", nil)
		notifier.Reset()
		status, out, raw := bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{a, b}, "action": "status", "status": "published"})
		if status != fiber.StatusOK || len(out.Results) != 2 || !out.Results[0].OK || !out.Results[1].OK {
			t.Fatalf("bulk = %d %s, want 200 with both ok", status, raw)
		}
		if n := len(notifier.Calls()); n != 2 {
			t.Fatalf("deploy notices = %d, want 2", n)
		}
	})

	t.Run("author publishes own and is refused the other", func(t *testing.T) {
		a := opsEntry(t, app, writer, "own-a", nil)
		b := opsEntry(t, app, other, "own-b", nil)
		status, out, raw := bulk(t, app, writer.token, map[string]any{"ids": []uuid.UUID{a, b}, "action": "status", "status": "published"})
		if status != fiber.StatusOK || len(out.Results) != 2 {
			t.Fatalf("bulk = %d %s", status, raw)
		}
		if !out.Results[0].OK || out.Results[1].OK || out.Results[1].Error != "forbidden" {
			t.Fatalf("results = %+v, want a ok and b forbidden", out.Results)
		}
		if s, _ := statusOf(b); s != "draft" {
			t.Fatalf("b status = %q, want draft", s)
		}
	})

	t.Run("set_author", func(t *testing.T) {
		a := opsEntry(t, app, writer, "move-a", nil)
		b := opsEntry(t, app, other, "move-b", nil)
		target := opsUser(t, pool, "author")
		status, out, raw := bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{a, b}, "action": "set_author", "author_id": target.id})
		if status != fiber.StatusOK || !out.Results[0].OK || !out.Results[1].OK {
			t.Fatalf("editor set_author = %d %s", status, raw)
		}
		for _, id := range []uuid.UUID{a, b} {
			if _, author := statusOf(id); author != target.id {
				t.Fatalf("author of %s = %s, want %s", id, author, target.id)
			}
		}
		if status, _, raw := bulk(t, app, writer.token, map[string]any{"ids": []uuid.UUID{a}, "action": "set_author", "author_id": writer.id}); status != fiber.StatusForbidden {
			t.Fatalf("author set_author = %d %s, want 403", status, raw)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, other.id); err != nil {
			t.Fatal(err)
		}
		status, _, raw = bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{a}, "action": "set_author", "author_id": other.id})
		if status != fiber.StatusUnprocessableEntity || !containsField(raw, "author_id") {
			t.Fatalf("deactivated author = %d %s, want 422 on author_id", status, raw)
		}
	})

	t.Run("add_tag refuses a tag in another language", func(t *testing.T) {
		tag := opsTerm(t, pool, "en", "bulk-tag")
		opsTerm(t, pool, "fr", "fr-tag")
		a := opsEntry(t, app, editor, "tag-a", nil)
		b := opsEntry(t, app, editor, "tag-b", map[string]any{"lang": "fr"})
		status, out, raw := bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{a, b}, "action": "add_tag", "term_id": tag})
		if status != fiber.StatusOK {
			t.Fatalf("add_tag = %d %s", status, raw)
		}
		if !out.Results[0].OK || out.Results[1].OK || out.Results[1].Error != "the tag is in another language than the entry" {
			t.Fatalf("results = %+v, want a ok and b a language error", out.Results)
		}
		if got := entryTermIDs(t, pool, a); !slices.Equal(got, []uuid.UUID{tag}) {
			t.Fatalf("a terms = %v, want [%s]", got, tag)
		}
	})

	t.Run("request validation", func(t *testing.T) {
		ids := make([]uuid.UUID, 101)
		for i := range ids {
			ids[i] = uuid.New()
		}
		for _, tc := range []struct {
			body  map[string]any
			field string
		}{
			{map[string]any{"ids": ids, "action": "status", "status": "published"}, "ids"},
			{map[string]any{"ids": ids[:1], "action": "export"}, "action"},
		} {
			status, _, raw := bulk(t, app, editor.token, tc.body)
			if status != fiber.StatusUnprocessableEntity || !containsField(raw, tc.field) {
				t.Fatalf("bulk %v = %d %s, want 422 on %s", tc.body["action"], status, raw, tc.field)
			}
		}
	})
}

// containsField reports whether a problem response names field as its
// invalid field.
func containsField(raw []byte, field string) bool {
	var problem struct {
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	return json.Unmarshal(raw, &problem) == nil && len(problem.Errors) == 1 && problem.Errors[0].Field == field
}
