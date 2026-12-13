package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/menus"
)

func TestMenuAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}

	unique := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	insertEntry := func(slug, status string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, 'page', $2, 'en', $3, $4, 'Menu API fixture', CASE WHEN $4 = 'published' THEN now() ELSE NULL END)`,
			id, slug, uuid.New(), status)
		if err != nil {
			t.Fatalf("insert entry %s: %v", slug, err)
		}
		return id
	}
	published := insertEntry("menu-api-published-"+unique, "published")
	draft := insertEntry("menu-api-draft-"+unique, "draft")
	location := "header" + unique[:8]

	putBody := map[string]any{
		"name": "Header",
		"items": []any{
			map[string]any{
				"label":    "Published",
				"entry_id": published.String(),
				"children": []any{
					map[string]any{"label": "Draft child", "entry_id": draft.String()},
				},
			},
			map[string]any{"label": "External", "url": "https://example.com/menu", "new_tab": true},
		},
	}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/menus/"+location+"/en", editorToken, putBody)
	if status != fiber.StatusOK {
		t.Fatalf("put status = %d body %s, want 200", status, raw)
	}
	created := decodeData[menus.Menu](t, raw)
	if created.Location != location || created.Lang != "en" || len(created.Items) != 2 {
		t.Fatalf("unexpected created menu: %+v", created)
	}
	if len(created.Items[0].Children) != 1 || created.Items[0].Children[0].ParentID == nil {
		t.Fatalf("created menu did not return the nested tree: %+v", created.Items)
	}
	oldItemID := created.Items[0].ID

	emptyMenu := map[string]any{"name": "Replacement", "items": []any{}}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/menus/"+location+"/en", editorToken, emptyMenu); status != fiber.StatusConflict {
		t.Fatalf("create over an existing menu status = %d body %s, want 409", status, raw)
	}
	_, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/menus/"+created.ID.String(), editorToken, nil)
	if kept := decodeData[menus.Menu](t, raw); kept.Name != "Header" || len(kept.Items) != 2 {
		t.Fatalf("refused create changed the menu: %+v", kept)
	}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/menus/new"+location+"/en", editorToken, emptyMenu)
	if status != fiber.StatusCreated {
		t.Fatalf("create status = %d body %s, want 201", status, raw)
	}
	if fresh := decodeData[menus.Menu](t, raw); fresh.Location != "new"+location || fresh.Name != "Replacement" {
		t.Fatalf("unexpected created menu: %+v", fresh)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/menus", editorToken, nil)
	if status != fiber.StatusOK {
		t.Fatalf("list status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]menus.Menu](t, raw)
	found := false
	for _, menu := range list {
		if menu.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created menu missing from admin list")
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/menus/"+created.ID.String(), editorToken, nil)
	if status != fiber.StatusOK {
		t.Fatalf("get status = %d body %s, want 200", status, raw)
	}
	got := decodeData[menus.Menu](t, raw)
	if got.ID != created.ID || len(got.Items) != 2 {
		t.Fatalf("unexpected admin get: %+v", got)
	}
	draftItem := got.Items[0].Children[0]
	if draftItem.Href != "/menu-api-draft-"+unique+"/" || draftItem.Entry == nil || draftItem.Entry.Status != "draft" ||
		draftItem.Entry.Title != "Menu API fixture" {
		t.Fatalf("admin get did not resolve the draft entry: %+v (entry %+v)", draftItem, draftItem.Entry)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert french language: %v", err)
	}
	copyPath := "/api/v1/admin/menus/" + location + "/fr/copy-from/en"
	status, raw = apiRequest(t, app, http.MethodPost, copyPath, editorToken, nil)
	if status != fiber.StatusCreated {
		t.Fatalf("copy status = %d body %s, want 201", status, raw)
	}
	if copied := decodeData[menus.Menu](t, raw); copied.Lang != "fr" || len(copied.Items) != 2 {
		t.Fatalf("unexpected copied menu: %+v", copied)
	}
	if status, raw = apiRequest(t, app, http.MethodPost, copyPath, editorToken, nil); status != fiber.StatusConflict {
		t.Fatalf("second copy status = %d body %s, want 409", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/menus/missing"+unique+"/fr/copy-from/en", editorToken, nil); status != fiber.StatusNotFound {
		t.Fatalf("copy of a missing menu status = %d body %s, want 404", status, raw)
	}
	for _, path := range []string{"/" + location + "/zz/copy-from/en", "/" + location + "/fr/copy-from/zz"} {
		if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/menus"+path, editorToken, nil); status != fiber.StatusUnprocessableEntity {
			t.Fatalf("copy %s status = %d body %s, want 422", path, status, raw)
		}
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/menus/"+location+"/en", "", nil)
	if status != fiber.StatusOK {
		t.Fatalf("public status = %d body %s, want 200", status, raw)
	}
	public := decodeData[menus.PublicMenu](t, raw)
	if len(public.Items) != 2 {
		t.Fatalf("public item count = %d, want 2: %+v", len(public.Items), public.Items)
	}
	if public.Items[0].Href != "/menu-api-published-"+unique+"/" {
		t.Fatalf("entry href = %q, want /menu-api-published-%s/", public.Items[0].Href, unique)
	}
	if len(public.Items[0].Children) != 0 {
		t.Fatalf("unpublished child remained public: %+v", public.Items[0].Children)
	}
	if public.Items[1].Href != "https://example.com/menu" || !public.Items[1].NewTab {
		t.Fatalf("unexpected external public item: %+v", public.Items[1])
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/menus/"+location+"/en", editorToken,
		map[string]any{"name": "Replacement", "items": []any{map[string]any{"label": "Only", "url": "/only/"}}})
	if status != fiber.StatusOK {
		t.Fatalf("replace status = %d body %s, want 200", status, raw)
	}
	replaced := decodeData[menus.Menu](t, raw)
	if replaced.ID != created.ID || len(replaced.Items) != 1 || replaced.Items[0].Label != "Only" {
		t.Fatalf("unexpected replacement: %+v", replaced)
	}
	var oldRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM menu_items WHERE id = $1`, oldItemID).Scan(&oldRows); err != nil {
		t.Fatalf("count old item: %v", err)
	}
	if oldRows != 0 {
		t.Fatal("replacing a menu through the API left an old item")
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/menus/unknown-menu/en", "", nil)
	if status != fiber.StatusOK {
		t.Fatalf("unknown public menu status = %d body %s, want 200", status, raw)
	}
	unknown := decodeData[menus.PublicMenu](t, raw)
	if len(unknown.Items) != 0 || unknown.ID != nil {
		t.Fatalf("unknown menu is not an empty tree: %+v", unknown)
	}

	status, _ = apiRequest(t, app, http.MethodDelete, "/api/v1/admin/menus/"+created.ID.String(), editorToken, nil)
	if status != fiber.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", status)
	}
}

func TestMenuAPIValidationAndCapability(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	author, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create author: %v", err)
	}
	authorToken, _, err := authStore.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatalf("create author token: %v", err)
	}
	entryID := uuid.New().String()
	unique := strings.ReplaceAll(uuid.NewString(), "-", "")[:8]

	cases := []struct {
		name string
		path string
		body map[string]any
	}{
		{"both targets", "/api/v1/admin/menus/both" + unique + "/en", map[string]any{"name": "Bad", "items": []any{
			map[string]any{"label": "Bad", "entry_id": entryID, "url": "/also/"},
		}}},
		{"unknown kind", "/api/v1/admin/menus/kind" + unique + "/en", map[string]any{"name": "Bad", "items": []any{
			map[string]any{"label": "Bad", "kind": "button"},
		}}},
		{"bad url", "/api/v1/admin/menus/url" + unique + "/en", map[string]any{"name": "Bad", "items": []any{
			map[string]any{"label": "Bad", "url": "not-a-url"},
		}}},
		{"bad location", "/api/v1/admin/menus/Bad_Location/en", map[string]any{"name": "Bad", "items": []any{}}},
		{"unknown language", "/api/v1/admin/menus/lang" + unique + "/xx", map[string]any{"name": "Bad", "items": []any{}}},
		{"unknown entry", "/api/v1/admin/menus/entry" + unique + "/en", map[string]any{"name": "Bad", "items": []any{
			map[string]any{"label": "Missing", "entry_id": entryID},
		}}},
	}
	for _, tc := range cases {
		status, raw := apiRequest(t, app, http.MethodPut, tc.path, editorToken, tc.body)
		if status != fiber.StatusUnprocessableEntity {
			t.Errorf("%s status = %d body %s, want 422", tc.name, status, raw)
		}
	}

	nested := map[string]any{"label": "leaf", "url": "/leaf/"}
	for range 4 {
		nested = map[string]any{"label": "parent", "url": "/parent/", "children": []any{nested}}
	}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/menus/deep"+unique+"/en", editorToken,
		map[string]any{"name": "Too deep", "items": []any{nested}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("depth status = %d body %s, want 422", status, raw)
	}

	status, _ = apiRequest(t, app, http.MethodGet, "/api/v1/admin/menus", authorToken, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("author list status = %d, want 403", status)
	}
}
