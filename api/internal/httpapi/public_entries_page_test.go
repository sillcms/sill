package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestPublicEntriesPageUsesCursorAndCounts(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	type page struct {
		Data       []content.Entry  `json:"data"`
		Counts     map[string]int64 `json:"counts"`
		NextCursor string           `json:"next_cursor"`
	}
	get := func(query string) page {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&type=post&"+query, "", nil)
		if status != fiber.StatusOK {
			t.Fatalf("GET %s status = %d body %s, want 200", query, status, raw)
		}
		var out page
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", query, err)
		}
		return out
	}
	before := get("limit=1").Counts["en"]

	editor, err := auth.NewStore(pool).CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	var ids []uuid.UUID
	for range 3 {
		entry, err := store.Create(ctx, content.Input{Type: "post", Slug: termSlug("paged"), Lang: "en", Title: "Paged"}, &editor)
		if err != nil {
			t.Fatalf("create entry: %v", err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, entry.ID) })
		if _, err := store.SetStatus(ctx, entry.ID, "published"); err != nil {
			t.Fatalf("publish entry: %v", err)
		}
		ids = append(ids, entry.ID)
	}

	first := get("limit=2")
	if len(first.Data) != 2 || first.Data[0].ID != ids[2] || first.Data[1].ID != ids[1] {
		t.Fatalf("first page = %+v, want the two newest posts", first.Data)
	}
	if got := first.Counts["en"] - before; got != 3 {
		t.Fatalf("en count grew by %d, want 3", got)
	}
	if first.NextCursor == "" {
		t.Fatal("first page has no next_cursor")
	}
	second := get("limit=2&cursor=" + url.QueryEscape(first.NextCursor))
	if len(second.Data) == 0 || second.Data[0].ID != ids[0] {
		t.Fatalf("second page = %+v, want the oldest new post first", second.Data)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&type=post", "", nil)
	if status != fiber.StatusOK {
		t.Fatalf("unpaged status = %d body %s", status, raw)
	}
	var unpaged map[string]json.RawMessage
	if err := json.Unmarshal(raw, &unpaged); err != nil {
		t.Fatalf("decode unpaged: %v", err)
	}
	if _, ok := unpaged["counts"]; !ok {
		t.Fatalf("unpaged response lacks counts: %s", raw)
	}
}

// Anyone can make up cursors without end, so only a page for one that Sill gave
// out may be stored.
func TestMadeUpCursorIsNotCacheable(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	lang := publicAPILanguage(t, pool)
	var termID uuid.UUID
	for i := range 2 {
		termID = uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
			VALUES ($1, 'tag', $2, $3, $3, $1)`, termID, lang, fmt.Sprintf("term-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 3, 1, 0, 0, 0, 123456000, time.UTC)
	for i := range 3 {
		published := base.Add(time.Duration(-i) * time.Second)
		id, _ := insertPublicAPIEntry(t, pool, lang, fmt.Sprintf("cursor-%d", i), "published", &published, nil, "", "")
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string) (header, next string) {
		t.Helper()
		res, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var body struct {
			Next string `json:"next_cursor"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, %v", path, res.StatusCode, err)
		}
		return res.Header.Get(fiber.HeaderCacheControl), body.Next
	}
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	entryMadeUp := func(real string) []string {
		at, id, _ := strings.Cut(real, "|")
		return []string{at + "|" + uuid.NewString(), "2026-02-01T00:00:00Z|" + id, strings.Replace(at, "Z", "000Z", 1) + "|" + id, strings.Replace(at, "Z", "001Z", 1) + "|" + id, at + "|" + strings.ToUpper(id)}
	}
	for path, madeUp := range map[string]func(string) []string{
		"/api/public/v1/entries?type=post&limit=1&lang=" + lang:        entryMadeUp,
		"/api/public/v1/terms/tag/" + lang + "/term-1/entries?limit=1": entryMadeUp,
		"/api/public/v1/terms?taxonomy=tag&limit=1&lang=" + lang: func(real string) []string {
			return []string{strings.Replace(real, "term-0", "term-00", 1), " " + real, strings.Replace(real, "tag", "category", 1)}
		},
	} {
		header, next := get(path)
		if next == "" || strings.Contains(header, "no-store") {
			t.Fatalf("GET %s: next_cursor %q, Cache-Control %q", path, next, header)
		}
		if header, _ := get(path + "&cursor=" + next); strings.Contains(header, "no-store") {
			t.Errorf("GET %s with its own next_cursor: Cache-Control %q, want it storable", path, header)
		}
		real, err := base64.RawURLEncoding.DecodeString(next)
		if err != nil {
			t.Fatal(err)
		}
		for _, cursor := range madeUp(string(real)) {
			if header, _ := get(path + "&cursor=" + encode(cursor)); !strings.Contains(header, "no-store") {
				t.Errorf("GET %s with cursor %q: Cache-Control %q, want no-store", path, cursor, header)
			}
		}
	}
}
