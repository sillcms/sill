package auth_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/terms"
)

func TestMiddlewareAuthenticationAndCapability(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)

	author, err := store.CreateUser(ctx, "author@example.com", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	authorToken, _, err := store.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := store.CreateUser(ctx, "editor@example.com", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	editorToken, editorTokenMeta, err := store.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	protected := app.Group("/admin", auth.Middleware(store))
	protected.Get("/entries", auth.Require(auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNoContent)
	})

	assertStatus := func(name, token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/admin/entries", nil)
		if token != "" {
			req.Header.Set(fiber.HeaderAuthorization, "Bearer "+token)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: got status %d, want %d", name, resp.StatusCode, want)
		}
	}

	assertStatus("without token", "", fiber.StatusUnauthorized)
	assertStatus("author lacks capability", authorToken, fiber.StatusForbidden)
	assertStatus("editor has capability", editorToken, fiber.StatusNoContent)

	var firstUsed time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_tokens WHERE id = $1`, editorTokenMeta.ID).Scan(&firstUsed); err != nil {
		t.Fatal(err)
	}
	assertStatus("editor again", editorToken, fiber.StatusNoContent)
	var secondUsed time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_tokens WHERE id = $1`, editorTokenMeta.ID).Scan(&secondUsed); err != nil {
		t.Fatal(err)
	}
	if !secondUsed.Equal(firstUsed) {
		t.Fatalf("last_used_at updated twice within a minute: %s then %s", firstUsed, secondUsed)
	}
}

func TestUserAndTokenRoutes(t *testing.T) {
	ctx, pool := testPool(t)
	authStore := auth.NewStore(pool)

	admin, err := authStore.CreateUser(ctx, "admin@example.com", "Administrator", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	adminToken, _, err := authStore.CreateToken(ctx, admin.ID, "bootstrap", nil)
	if err != nil {
		t.Fatal(err)
	}
	author, err := authStore.CreateUser(ctx, "route-author@example.com", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	authorToken, _, err := authStore.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	app := httpapi.New(httpapi.Deps{
		Pool:        pool,
		Store:       content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
		Terms:       terms.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
		Auth:        authStore,
		PublicToken: "public-token-for-tests",
	})
	request := func(method, path, token string, body []byte) *http.Response {
		t.Helper()
		var reader *bytes.Reader
		if body == nil {
			reader = bytes.NewReader(nil)
		} else {
			reader = bytes.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		if token != "" {
			req.Header.Set(fiber.HeaderAuthorization, "Bearer "+token)
		}
		if body != nil {
			req.Header.Set(fiber.HeaderContentType, "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := request(http.MethodGet, "/api/v1/admin/users", authorToken, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("author manage users: got status %d, want %d", resp.StatusCode, fiber.StatusForbidden)
	}

	body, _ := json.Marshal(map[string]string{"email": "created@example.com", "name": "Created", "role": "editor"})
	resp = request(http.MethodPost, "/api/v1/admin/users", adminToken, body)
	createdBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("create user: got status %d: %s", resp.StatusCode, createdBody)
	}
	var createdUser struct {
		Data auth.User `json:"data"`
	}
	if err := json.Unmarshal(createdBody, &createdUser); err != nil {
		t.Fatal(err)
	}

	body, _ = json.Marshal(map[string]string{"role": "contributor"})
	resp = request(http.MethodPut, "/api/v1/admin/users/"+createdUser.Data.ID.String()+"/role", adminToken, body)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("change role: got status %d, want %d", resp.StatusCode, fiber.StatusOK)
	}
	resp = request(http.MethodDelete, "/api/v1/admin/users/"+createdUser.Data.ID.String(), adminToken, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusNoContent {
		t.Fatalf("delete user: got status %d, want %d", resp.StatusCode, fiber.StatusNoContent)
	}

	resp = request(http.MethodPost, "/api/v1/admin/tokens", adminToken, nil)
	tokenBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("create token without a body: got status %d: %s", resp.StatusCode, tokenBody)
	}
	var createdToken struct {
		Data struct {
			ID        string `json:"id"`
			Plaintext string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(tokenBody, &createdToken); err != nil {
		t.Fatal(err)
	}
	if createdToken.Data.ID == "" || len(createdToken.Data.Plaintext) != len(auth.TokenPrefix)+64 {
		t.Fatalf("create token response missing id or one-time token: %s", tokenBody)
	}
	resp = request(http.MethodGet, "/api/v1/admin/tokens", adminToken, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("list tokens: got status %d, want %d", resp.StatusCode, fiber.StatusOK)
	}
	resp = request(http.MethodDelete, "/api/v1/admin/tokens/"+createdToken.Data.ID, adminToken, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusNoContent {
		t.Fatalf("revoke token: got status %d, want %d", resp.StatusCode, fiber.StatusNoContent)
	}
}

func TestAuthorCannotEditAnotherAuthorsEntry(t *testing.T) {
	ctx, pool := testPool(t)
	authStore := auth.NewStore(pool)

	first, err := authStore.CreateUser(ctx, "first@example.com", "First author", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	firstToken, _, err := authStore.CreateToken(ctx, first.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := authStore.CreateUser(ctx, "second@example.com", "Second author", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}

	contentStore := content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	entry, err := contentStore.Create(ctx, content.Input{
		Type:  "post",
		Slug:  "second-author-post",
		Lang:  "en",
		Title: "Second author's post",
	}, &second)
	if err != nil {
		t.Fatal(err)
	}

	app := httpapi.New(httpapi.Deps{
		Pool:        pool,
		Store:       contentStore,
		Terms:       terms.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
		Auth:        authStore,
		PublicToken: "public-token-for-tests",
	})
	body, _ := json.Marshal(map[string]any{
		"type":  "post",
		"slug":  "second-author-post",
		"lang":  "en",
		"title": "Edited by first author",
		"body":  []any{},
		"seo":   map[string]any{},
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String(), bytes.NewReader(body))
	req.Header.Set(fiber.HeaderAuthorization, "Bearer "+firstToken)
	req.Header.Set(fiber.HeaderContentType, "application/json")
	req.Header.Set(fiber.HeaderIfMatch, `"1"`)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("got status %d, want %d", resp.StatusCode, fiber.StatusForbidden)
	}
}
