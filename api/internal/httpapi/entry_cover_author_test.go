package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestEntryCoverExcerptAndAuthorThroughAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	writerToken, _, err := authStore.CreateToken(ctx, writer.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	cover := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
		VALUES ($1, $2, 'c.png', 'image/png', 1, '')`, cover, "cover/"+cover.String()+".png"); err != nil {
		t.Fatal(err)
	}

	slug := "api-cover-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editorToken, map[string]any{
		"type": "post", "slug": slug, "lang": "en", "title": "Cover",
		"cover_media_id": cover, "excerpt": "Summary", "author_id": writer.ID,
	})
	if status != fiber.StatusCreated {
		t.Fatalf("create status = %d body %s", status, raw)
	}
	var created struct {
		Data struct {
			ID      uuid.UUID `json:"id"`
			Version int       `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	type entryBody struct {
		Excerpt string `json:"excerpt"`
		Cover   *struct {
			ID  uuid.UUID `json:"id"`
			URL string    `json:"url"`
		} `json:"cover"`
		Author *struct {
			ID   uuid.UUID `json:"id"`
			Name string    `json:"name"`
		} `json:"author"`
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+created.Data.ID.String(), writerToken, nil)
	if status != fiber.StatusOK {
		t.Fatalf("get status = %d body %s", status, raw)
	}
	var got struct{ Data entryBody }
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Excerpt != "Summary" || got.Data.Cover == nil || got.Data.Cover.URL != "/media/cover/"+cover.String()+".png" ||
		got.Data.Author == nil || got.Data.Author.ID != writer.ID || got.Data.Author.Name != "Writer" {
		t.Fatalf("get body = %s", raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?q="+slug, writerToken, nil)
	var list struct{ Data []entryBody }
	if err := json.Unmarshal(raw, &list); err != nil || status != fiber.StatusOK {
		t.Fatalf("list status = %d body %s", status, raw)
	}
	if len(list.Data) != 1 || list.Data[0].Cover == nil || list.Data[0].Author == nil {
		t.Fatalf("list body = %s", raw)
	}

	path := "/api/v1/admin/entries/" + created.Data.ID.String()
	ifMatch := http.Header{"If-Match": {fmt.Sprintf(`"%d"`, created.Data.Version)}}
	status, raw, _ = apiRequestHeader(t, app, http.MethodPut, path, writerToken, map[string]any{
		"type": "post", "slug": slug, "lang": "en", "title": "Cover", "author_id": editor.ID,
	}, ifMatch)
	if status != fiber.StatusForbidden {
		t.Fatalf("author reassigning status = %d body %s, want 403", status, raw)
	}
	status, raw, _ = apiRequestHeader(t, app, http.MethodPut, path, editorToken, map[string]any{
		"type": "post", "slug": slug, "lang": "en", "title": "Cover", "cover_media_id": uuid.New(),
	}, ifMatch)
	if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "cover_media_id") {
		t.Fatalf("unknown cover status = %d body %s, want 422 on cover_media_id", status, raw)
	}

	badSlug := "api-bad-utf8-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/admin/entries"},
		{http.MethodPut, path},
	} {
		body := `{"type":"post","slug":"` + badSlug + `","lang":"en","title":"Bad","excerpt":"bad` + "\xff" + `text"}`
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+editorToken)
		req.Header.Set("If-Match", ifMatch.Get("If-Match"))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusBadRequest || !strings.Contains(string(raw), "invalid JSON body") {
			t.Errorf("%s with invalid UTF-8 status = %d body %s, want 400 invalid JSON body", tc.method, resp.StatusCode, raw)
		}
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE slug = $1 OR (id = $2 AND excerpt <> 'Summary')`,
		badSlug, created.Data.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Errorf("invalid UTF-8 bodies stored %d entries", stored)
	}
}
