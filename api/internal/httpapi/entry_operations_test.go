package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/terms"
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
		_ = resp.Body.Close()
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

// scopedToken issues a read/write token for userID limited to scopes.
func scopedToken(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, scopes ...auth.Capability) string {
	t.Helper()
	names := make([]string, len(scopes))
	for i, s := range scopes {
		names[i] = string(s)
	}
	return issue(t, auth.NewStore(pool), userID, auth.NewToken{Name: "scoped", Scopes: names})
}

func TestDuplicateNeedsReadScope(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	writer := opsUser(t, pool, "author")
	src := opsEntry(t, app, writer, "secret", nil)

	createOnly := scopedToken(t, pool, writer.id, auth.CapEntriesCreate)
	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", createOnly, nil); status != fiber.StatusForbidden {
		t.Fatalf("duplicate with an entries:create-only token = %d %s, want 403", status, raw)
	}
	readCreate := scopedToken(t, pool, writer.id, auth.CapEntriesCreate, auth.CapEntriesRead)
	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", readCreate, nil); status != fiber.StatusCreated {
		t.Fatalf("duplicate with entries:create and entries:read = %d %s, want 201", status, raw)
	}
}

func TestDuplicateLongTitle(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	title := strings.Repeat("é", 249) + "x" // 499 bytes, within the 500-byte limit
	src := opsEntry(t, app, editor, "long", map[string]any{"title": title})
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", editor.token, nil)
	if status != fiber.StatusCreated {
		t.Fatalf("duplicate = %d %s, want 201", status, raw)
	}
	var got struct{ Data content.Entry }
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("é", 246) + " (copy)"
	if got.Data.Title != want {
		t.Fatalf("copy title = %q (%d bytes), want %q", got.Data.Title, len(got.Data.Title), want)
	}
}

func TestDuplicateRetriesTakenSlug(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	src := opsEntry(t, app, editor, "race", nil)
	// Stand in for a concurrent create that takes the chosen slug between the
	// pick and the insert: the first insert of race-copy fails as a unique
	// violation. A sequence counts the attempts because it survives rollback.
	if _, err := pool.Exec(t.Context(), `
		CREATE SEQUENCE race_copy_attempts;
		CREATE FUNCTION race_copy_squatter() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.slug = 'race-copy' AND nextval('race_copy_attempts') = 1 THEN
				RAISE unique_violation USING MESSAGE = 'slug taken by a concurrent create';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER race_copy_squatter BEFORE INSERT ON entries FOR EACH ROW EXECUTE FUNCTION race_copy_squatter();`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TRIGGER race_copy_squatter ON entries;
			DROP FUNCTION race_copy_squatter(); DROP SEQUENCE race_copy_attempts`); err != nil {
			t.Error(err)
		}
	})
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+src.String()+"/duplicate", editor.token, nil)
	if status != fiber.StatusCreated {
		t.Fatalf("duplicate after a slug conflict = %d %s, want 201", status, raw)
	}
}

func TestBulkFollowsTokenScopes(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	writer := opsUser(t, pool, "author")
	tag := opsTerm(t, pool, "en", "scoped-tag")

	own := opsEntry(t, app, writer, "scoped-own", nil)
	publishOnly := scopedToken(t, pool, writer.id, auth.CapEntriesPublishOwn)
	status, out, raw := bulk(t, app, publishOnly, map[string]any{"ids": []uuid.UUID{own}, "action": "status", "status": "published"})
	if status != fiber.StatusOK || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("publish with an entries:publish_own-only token = %d %s, want 200 ok", status, raw)
	}

	target := opsUser(t, pool, "author")
	editAny := scopedToken(t, pool, editor.id, auth.CapEntriesEditAny)
	status, out, raw = bulk(t, app, editAny, map[string]any{"ids": []uuid.UUID{own}, "action": "set_author", "author_id": target.id})
	if status != fiber.StatusOK || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("set_author with an entries:edit_any-only token = %d %s, want 200 ok", status, raw)
	}
	status, out, raw = bulk(t, app, editAny, map[string]any{"ids": []uuid.UUID{own}, "action": "add_tag", "term_id": tag})
	if status != fiber.StatusOK || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("add_tag with an entries:edit_any-only token = %d %s, want 200 ok", status, raw)
	}

	readOnly := scopedToken(t, pool, editor.id, auth.CapEntriesRead)
	if status, _, raw := bulk(t, app, readOnly, map[string]any{"ids": []uuid.UUID{own}, "action": "status", "status": "draft"}); status != fiber.StatusForbidden {
		t.Fatalf("bulk with an entries:read-only token = %d %s, want 403", status, raw)
	}
}

func TestSingleEntryRoutesAcceptAnyOnlyScopes(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	writer := opsUser(t, pool, "author")
	own := opsEntry(t, app, writer, "any-scopes", nil)
	base := "/api/v1/admin/entries/" + own.String()

	editAny := scopedToken(t, pool, editor.id, auth.CapEntriesEditAny)
	readOnly := scopedToken(t, pool, editor.id, auth.CapEntriesRead)
	put := map[string]any{"type": "post", "slug": "any-scopes", "lang": "en", "title": "Changed",
		"body": []any{map[string]any{"_type": "block", "_key": "a", "style": "normal",
			"children": []any{map[string]any{"_type": "span", "_key": "b", "text": "x"}}}}}
	if status, raw := opsJSON(t, app, http.MethodPut, base, readOnly, put); status != fiber.StatusForbidden {
		t.Fatalf("PUT entry with an entries:read-only token = %d %s, want 403", status, raw)
	}
	body, err := json.Marshal(put)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, base, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+editAny)
	req.Header.Set("If-Match", `"1"`)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("PUT another user's entry with an entries:edit_any-only token = %d, want 200", resp.StatusCode)
	}
	status, raw := opsJSON(t, app, http.MethodPut, base+"/assignees", editAny, map[string]any{"editor_id": editor.id})
	if status != fiber.StatusOK {
		t.Fatalf("PUT assignees with an entries:edit_any-only token = %d %s, want 200", status, raw)
	}
	var assigned struct{ Data content.Assignment }
	if err := json.Unmarshal(raw, &assigned); err != nil {
		t.Fatal(err)
	}
	if assigned.Data.EditorID == nil || *assigned.Data.EditorID != editor.id {
		t.Fatalf("assignment editor = %v, want %s", assigned.Data.EditorID, editor.id)
	}
	if status, raw := opsJSON(t, app, http.MethodDelete, base+"/assignees/"+editor.id.String(), editAny, nil); status != fiber.StatusOK {
		t.Fatalf("DELETE assignee with an entries:edit_any-only token = %d %s, want 200", status, raw)
	}

	publishAny := scopedToken(t, pool, editor.id, auth.CapEntriesPublishAny)
	if status, raw := opsJSON(t, app, http.MethodPost, base+"/status", readOnly, map[string]any{"status": "published"}); status != fiber.StatusForbidden {
		t.Fatalf("status with an entries:read-only token = %d %s, want 403", status, raw)
	}
	if status, raw := opsJSON(t, app, http.MethodPost, base+"/status", publishAny, map[string]any{"status": "published"}); status != fiber.StatusOK {
		t.Fatalf("status with an entries:publish_any-only token = %d %s, want 200", status, raw)
	}

	deleteAny := scopedToken(t, pool, editor.id, auth.CapEntriesDeleteAny)
	if status, raw := opsJSON(t, app, http.MethodDelete, base, readOnly, nil); status != fiber.StatusForbidden {
		t.Fatalf("DELETE entry with an entries:read-only token = %d %s, want 403", status, raw)
	}
	if status, raw := opsJSON(t, app, http.MethodDelete, base, deleteAny, nil); status != fiber.StatusNoContent {
		t.Fatalf("DELETE another user's entry with an entries:delete_any-only token = %d %s, want 204", status, raw)
	}
}

func TestBulkAddTagKeepsEntryVersion(t *testing.T) {
	notifier := &testdb.Notifier{}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Store = content.NewStore(d.Pool, notifier) })
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	tag := opsTerm(t, pool, "en", "keep-version")
	id := opsEntry(t, app, editor, "keep-version", nil)
	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", editor.token,
		map[string]any{"status": "published"}); status != fiber.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	version := func() int {
		var v int
		if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	notifier.Reset()
	status, out, raw := bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{id}, "action": "add_tag", "term_id": tag})
	if status != fiber.StatusOK || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("add_tag = %d %s", status, raw)
	}
	if after := version(); after != before {
		t.Fatalf("entry version after add_tag = %d, want %d unchanged", after, before)
	}
	if tags := notifier.Tags(); !slices.Contains(tags, "term:"+tag.String()) || !slices.Contains(tags, "entry:"+id.String()) {
		t.Fatalf("deploy tags = %v, want the entry and the new tag", tags)
	}
}

func TestBulkSetAuthorRechecksAuthorPerEntry(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	editor := opsUser(t, pool, "editor")
	target := opsUser(t, pool, "author")
	id := opsEntry(t, app, editor, "recheck", nil)

	// Deactivate the target in a transaction that commits only once the bulk
	// request is past its up-front check and waiting on the user row.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, target.id); err != nil {
		t.Fatal(err)
	}
	type result struct {
		status int
		out    bulkResponse
		raw    []byte
	}
	done := make(chan result, 1)
	go func() {
		status, out, raw := bulk(t, app, editor.token, map[string]any{"ids": []uuid.UUID{id}, "action": "set_author", "author_id": target.id})
		done <- result{status, out, raw}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%FROM users WHERE id = $1 FOR SHARE%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("set_author finished without waiting on the user row: %d %s", r.status, r.raw)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("set_author never waited on the user row")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.status != fiber.StatusOK || len(r.out.Results) != 1 || r.out.Results[0].OK {
		t.Fatalf("set_author to a user deactivated mid-request = %d %s, want a per-entry refusal", r.status, r.raw)
	}
	var author uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT author_id FROM entries WHERE id = $1`, id).Scan(&author); err != nil {
		t.Fatal(err)
	}
	if author != editor.id {
		t.Fatalf("author = %s, want %s unchanged", author, editor.id)
	}
}

// A scheduled entry goes live without another check, so changing one needs the
// right to publish it, whatever the write.
func TestScheduledEntryIsChangedOnlyByWhoMayPublishIt(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	withdrawnEditor, _ := releaseUser(t, pool, auth.RoleEditor)
	setCanPublish(t, pool, withdrawnEditor.id, false)
	editOnly, _, err := auth.NewStore(pool).IssueToken(t.Context(), editor.id, auth.Credential{}, auth.NewToken{Name: "edit only",
		Access: auth.AccessReadWrite, Scopes: []string{string(auth.CapEntriesRead), string(auth.CapEntriesEditOwn), string(auth.CapEntriesEditAny)}})
	if err != nil {
		t.Fatal(err)
	}
	tag := opsTerm(t, pool, "en", "sched-tag-"+uuid.NewString()[:8])
	e := createReleaseEntry(t, pool, authorUser, "post", "sched-"+uuid.NewString()[:8], "First title")
	path := "/api/v1/admin/entries/" + e.ID.String()

	save := func(query, token string, fields map[string]any) (int, []byte) {
		t.Helper()
		body := map[string]any{"type": e.Type, "slug": e.Slug, "lang": e.Lang, "title": "Reviewed title"}
		for k, v := range fields {
			body[k] = v
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPut, path+query, strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, e.ID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("If-Match", strconv.Quote(strconv.Itoa(version)))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, out
	}
	// The second save leaves "First title" behind as a revision to restore.
	if status, raw := save("", author.token, nil); status != http.StatusOK {
		t.Fatalf("author saves the draft = %d %s", status, raw)
	}
	var revision uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM entry_revisions WHERE entry_id = $1 ORDER BY created_at LIMIT 1`, e.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	publishAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if status, raw := opsJSON(t, app, http.MethodPost, path+"/status", editor.token, map[string]any{"status": "scheduled", "publish_at": publishAt}); status != http.StatusOK {
		t.Fatalf("editor schedules = %d %s", status, raw)
	}

	type snapshot struct {
		title, status string
		publishAt     time.Time
		author        uuid.UUID
		version       int
		terms         int
	}
	read := func() (s snapshot) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT title, status, publish_at, author_id, version,
			(SELECT count(*) FROM entry_terms WHERE entry_id = id) FROM entries WHERE id = $1`, e.ID).
			Scan(&s.title, &s.status, &s.publishAt, &s.author, &s.version, &s.terms); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := read()

	bulkWrite := func(token string, body map[string]any) (int, []byte) {
		t.Helper()
		body["ids"] = []uuid.UUID{e.ID}
		status, out, raw := bulk(t, app, token, body)
		// Bulk reports each entry's refusal in its own result.
		if status == http.StatusOK && len(out.Results) == 1 && out.Results[0].Error == "forbidden" {
			return http.StatusForbidden, raw
		}
		return status, raw
	}
	writes := []struct {
		name string
		do   func(token string) (int, []byte)
	}{
		{"content", func(token string) (int, []byte) { return save("", token, map[string]any{"title": "Swapped"}) }},
		{"autosave", func(token string) (int, []byte) {
			return save("?autosave=1", token, map[string]any{"title": "Swapped"})
		}},
		{"publish_at", func(token string) (int, []byte) {
			return save("", token, map[string]any{"publish_at": time.Now().Add(time.Minute)})
		}},
		{"restore", func(token string) (int, []byte) {
			return opsJSON(t, app, http.MethodPost, path+"/revisions/"+revision.String()+"/restore", token, nil)
		}},
		{"terms", func(token string) (int, []byte) {
			return opsJSON(t, app, http.MethodPut, path+"/terms", token, map[string]any{"term_ids": []uuid.UUID{tag}})
		}},
		{"bulk add_tag", func(token string) (int, []byte) {
			return bulkWrite(token, map[string]any{"action": "add_tag", "term_id": tag})
		}},
		{"bulk set_author", func(token string) (int, []byte) {
			return bulkWrite(token, map[string]any{"action": "set_author", "author_id": editor.id})
		}},
		{"bulk status", func(token string) (int, []byte) {
			return bulkWrite(token, map[string]any{"action": "status", "status": "published"})
		}},
	}

	setCanPublish(t, pool, author.id, false)
	for _, who := range []struct{ name, token string }{
		{"withdrawn author", author.token}, {"withdrawn editor", withdrawnEditor.token}, {"edit-only token", editOnly},
	} {
		for _, w := range writes {
			if status, raw := w.do(who.token); status != http.StatusForbidden {
				t.Errorf("%s by a %s = %d %s, want 403", w.name, who.name, status, raw)
			}
			if after := read(); after != before {
				t.Errorf("%s by a %s changed the entry from %+v to %+v", w.name, who.name, before, after)
				before = after
			}
		}
	}

	// Whoever may publish the entry keeps editing it in place.
	setCanPublish(t, pool, author.id, true)
	for _, w := range writes {
		// Bulk answers 200 even when the entry's write failed, so it is checked below.
		if strings.HasPrefix(w.name, "bulk ") {
			continue
		}
		if status, raw := w.do(author.token); status != http.StatusOK {
			t.Errorf("%s by the author who may publish = %d %s, want 200", w.name, status, raw)
		}
	}
	added := opsTerm(t, pool, "en", "sched-added-"+uuid.NewString()[:8])
	for _, w := range []struct {
		body   map[string]any
		stored string
		args   []any
	}{
		{map[string]any{"action": "add_tag", "term_id": added},
			`SELECT EXISTS (SELECT 1 FROM entry_terms WHERE entry_id = $1 AND term_id = $2)`, []any{e.ID, added}},
		{map[string]any{"action": "status", "status": "published"},
			`SELECT status = 'published' FROM entries WHERE id = $1`, []any{e.ID}},
	} {
		w.body["ids"] = []uuid.UUID{e.ID}
		status, out, raw := bulk(t, app, author.token, w.body)
		if status != http.StatusOK || len(out.Results) != 1 || !out.Results[0].OK {
			t.Errorf("bulk %s by the author who may publish = %d %s, want one successful result", w.body["action"], status, raw)
		}
		var stored bool
		if err := pool.QueryRow(t.Context(), w.stored, w.args...).Scan(&stored); err != nil || !stored {
			t.Errorf("bulk %s was not stored: %v", w.body["action"], err)
		}
	}
}

// The handler authorises on a read outside the write, so the store must check
// again: an editor can schedule the entry in between.
func TestStoreRefusesASaveOfAnEntryScheduledMeanwhile(t *testing.T) {
	_, pool, _ := releaseApp(t)
	_, author := releaseUser(t, pool, auth.RoleAuthor)
	author.PublishingWithdrawn = true
	store := content.NewStore(pool, &testdb.Notifier{})
	e := createReleaseEntry(t, pool, author, "post", "sched-race-"+uuid.NewString()[:8], "Reviewed title")
	at := time.Now().Add(time.Hour)
	if _, err := store.SetStatus(t.Context(), e.ID, "scheduled", &at); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), e.ID, content.Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Title: "Swapped"}, author); !errors.Is(err, content.ErrForbidden) {
		t.Errorf("save = %v, want ErrForbidden", err)
	}
	tag := opsTerm(t, pool, "en", "sched-race-tag-"+uuid.NewString()[:8])
	if err := terms.NewStore(pool, &testdb.Notifier{}).SetEntryTermsBy(t.Context(), e.ID, []uuid.UUID{tag}, "", author); !errors.Is(err, content.ErrForbidden) {
		t.Errorf("set terms = %v, want ErrForbidden", err)
	}
}
