package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestListEntriesCountsAndFilters(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	author, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	authorToken, _, err := authStore.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	editorUser, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editorUser.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	prefix := "list-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12] + "-"
	for i, by := range []*auth.User{&author, &author, &editorUser} {
		if _, err := store.Create(ctx, content.Input{Type: "post", Slug: prefix + string(rune('a'+i)), Lang: "en", Title: "T"}, by); err != nil {
			t.Fatal(err)
		}
	}

	type page struct {
		Data []struct {
			Slug   string `json:"slug"`
			Author struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"data"`
		Total        int64            `json:"total"`
		StatusCounts map[string]int64 `json:"status_counts"`
		AuthorCounts []struct {
			ID    uuid.UUID `json:"id"`
			Count int64     `json:"count"`
		} `json:"author_counts"`
	}
	get := func(token, query string) page {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?q="+prefix+"&"+query, token, nil)
		if status != http.StatusOK {
			t.Fatalf("GET ?%s = %d %s", query, status, raw)
		}
		var p page
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	all := get(editorToken, "limit=1&sort=title")
	if len(all.Data) != 1 || all.Total != 3 || all.StatusCounts["draft"] != 3 || len(all.AuthorCounts) != 2 {
		t.Errorf("editor list = %+v, want 1 row of 3, 3 drafts, 2 authors", all)
	}
	mine := get(editorToken, "author="+author.ID.String())
	if mine.Total != 2 || len(mine.AuthorCounts) != 2 || mine.Data[0].Author.Name != "Writer" {
		t.Errorf("author filter = %+v, want 2 of Writer's entries and counts for both authors", mine)
	}
	// An author sees only their own entries, in the counts too.
	own := get(authorToken, "")
	if own.Total != 2 || len(own.AuthorCounts) != 1 || own.AuthorCounts[0].ID != author.ID {
		t.Errorf("author's list = %+v, want only their 2 entries", own)
	}

	for _, query := range []string{"sort=slug", "author=me", "tag=x", "updated_from=2026-13-01", "updated_to=yesterday", "publish_month=2026-3"} {
		if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?"+query, editorToken, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("GET ?%s = %d %s, want 422", query, status, raw)
		}
	}
}
