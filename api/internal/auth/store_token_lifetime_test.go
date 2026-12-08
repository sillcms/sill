package auth_test

import (
	"encoding/json"
	"errors"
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

func TestMaxTokenLifetimeCapsNewTokenExpiry(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	store.MaxTokenLifetime = time.Hour
	u, err := store.CreateUser(ctx, "capped@example.com", "Capped", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Hour)
	sooner := time.Now().Add(30 * time.Minute).Truncate(time.Microsecond)
	for name, in := range map[string]*time.Time{"no expiry": nil, "later expiry": &later} {
		_, tok, err := store.CreateToken(ctx, u.ID, name, in)
		if err != nil {
			t.Fatal(err)
		}
		if tok.ExpiresAt == nil || tok.ExpiresAt.After(time.Now().Add(time.Hour)) || tok.ExpiresAt.Before(time.Now().Add(59*time.Minute)) {
			t.Fatalf("%s: expires_at %v, want about one hour from now", name, tok.ExpiresAt)
		}
	}
	_, tok, err := store.CreateToken(ctx, u.ID, "sooner", &sooner)
	if err != nil {
		t.Fatal(err)
	}
	if tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(sooner) {
		t.Fatalf("sooner: expires_at %v, want %v", tok.ExpiresAt, sooner)
	}
}

func TestMaxTokenLifetimeRefusesOlderTokens(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "old@example.com", "Old", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, tok, err := store.CreateToken(ctx, u.ID, "old", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_tokens SET created_at = now() - interval '2 hours' WHERE id = $1`, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ResolveToken(ctx, plaintext); err != nil {
		t.Fatalf("without a maximum lifetime: %v", err)
	}
	store.MaxTokenLifetime = 3 * time.Hour
	if _, _, err := store.ResolveToken(ctx, plaintext); err != nil {
		t.Fatalf("younger than the maximum lifetime: %v", err)
	}
	store.MaxTokenLifetime = time.Hour
	if _, _, err := store.ResolveToken(ctx, plaintext); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("older than the maximum lifetime: got %v, want ErrInvalidToken", err)
	}
}

func TestResolveTokenRefusesExpiredToken(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	u, err := store.CreateUser(ctx, "expired@example.com", "Expired", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, tok, err := store.CreateToken(ctx, u.ID, "expired", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_tokens SET expires_at = now() - interval '1 second' WHERE id = $1`, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ResolveToken(ctx, plaintext); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("got %v, want ErrInvalidToken", err)
	}
}

func TestAdminTokenListShowsLastUsedAt(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	admin, err := store.CreateUser(ctx, "lastused-admin@example.com", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	adminToken, _, err := store.CreateToken(ctx, admin.ID, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	author, err := store.CreateUser(ctx, "lastused-author@example.com", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	authorToken, authorTok, err := store.CreateToken(ctx, author.ID, "author", nil)
	if err != nil {
		t.Fatal(err)
	}
	app := httpapi.New(httpapi.Deps{
		Pool:        pool,
		Store:       content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
		Terms:       terms.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
		Auth:        store,
		PublicToken: "public-token-for-tests",
	})
	list := func() map[string]json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users/"+author.ID.String()+"/tokens", nil)
		req.Header.Set(fiber.HeaderAuthorization, "Bearer "+adminToken)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("list tokens: status %d: %s", resp.StatusCode, body)
		}
		var out struct {
			Data []map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &out); err != nil || len(out.Data) != 1 {
			t.Fatalf("list tokens: %s (%v)", body, err)
		}
		return out.Data[0]
	}

	if got, ok := list()["last_used_at"]; !ok || string(got) != "null" {
		t.Fatalf("before use: last_used_at = %s (present %v), want null", got, ok)
	}
	if _, _, err := store.ResolveToken(ctx, authorToken); err != nil {
		t.Fatal(err)
	}
	var used time.Time
	if err := json.Unmarshal(list()["last_used_at"], &used); err != nil || time.Since(used) > time.Minute {
		t.Fatalf("after use: last_used_at %v (%v), want about now", used, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = now() - interval '2 minutes' WHERE id = $1`, authorTok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ResolveToken(ctx, authorToken); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(list()["last_used_at"], &used); err != nil || time.Since(used) > time.Minute {
		t.Fatalf("stale last_used_at not moved forward: %v (%v)", used, err)
	}
}
