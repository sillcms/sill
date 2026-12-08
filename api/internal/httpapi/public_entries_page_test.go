package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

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
