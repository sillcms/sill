package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/previews"
	"gocms/api/internal/testdb"
)

type previewLinkResponse struct {
	previews.Link
	Token string `json:"token"`
	URL   string `json:"url"`
}

func TestPreviewLinkShowsWorkingDraftAndCountsOpens(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "share-" + uuid.NewString()[:8]
	e := publishedPage(t, app, editor, slug, "Live title")
	if status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Draft title"}); status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	links := "/api/v1/admin/entries/" + e.ID.String() + "/preview-links"

	status, raw := apiRequest(t, app, http.MethodPost, links, editor, map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("create link: %d %s", status, raw)
	}
	created := decodeData[previewLinkResponse](t, raw)
	if !strings.HasPrefix(created.Token, previews.TokenPrefix) || created.URL != "https://example.test/preview/"+created.Token+"/" {
		t.Fatalf("token %q url %q", created.Token, created.URL)
	}
	if created.Status != "active" || created.OpenCount != 0 || created.ExpiresAt.Before(time.Now().Add(previews.DefaultLifetime-time.Minute)) {
		t.Fatalf("created link = %+v", created.Link)
	}

	for range 2 {
		status, raw = apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": created.Token})
		if status != http.StatusOK {
			t.Fatalf("open preview: %d %s", status, raw)
		}
	}
	var opened struct {
		Data publicEntry `json:"data"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	if opened.Data.ID != e.ID || opened.Data.Title != "Draft title" {
		t.Fatalf("preview shows %s %q, want the working draft of %s", opened.Data.ID, opened.Data.Title, e.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, links, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("list: %d %s", status, raw)
	}
	if strings.Contains(string(raw), created.Token) {
		t.Fatal("list response carries the token")
	}
	list := decodeData[[]previews.Link](t, raw)
	if len(list) != 1 || list[0].OpenCount != 2 || list[0].LastOpenedAt == nil {
		t.Fatalf("list = %+v, want one link opened twice", list)
	}

	status, raw = apiRequest(t, app, http.MethodDelete, links+"/"+created.ID.String(), editor, nil)
	if status != http.StatusOK || decodeData[previews.Link](t, raw).Status != "revoked" {
		t.Fatalf("turn off: %d %s", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": created.Token}); status != http.StatusGone {
		t.Fatalf("revoked link: %d %s, want 410", status, raw)
	}
	if status, _ = apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": previews.TokenPrefix + "unknown"}); status != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404", status)
	}
}

func TestPreviewLinkExpiryIsBounded(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	e := publishedPage(t, app, editor, "bounded-"+uuid.NewString()[:8], "Bounded")
	links := "/api/v1/admin/entries/" + e.ID.String() + "/preview-links"

	for _, expires := range []time.Time{time.Now().Add(-time.Minute), time.Now().Add(previews.MaxLifetime + time.Hour)} {
		if status, raw := apiRequest(t, app, http.MethodPost, links, editor, map[string]any{"expires_at": expires}); status != http.StatusUnprocessableEntity {
			t.Fatalf("expires_at %s: %d %s, want 422", expires, status, raw)
		}
	}
	want := time.Now().Add(time.Hour).Truncate(time.Second)
	status, raw := apiRequest(t, app, http.MethodPost, links, editor, map[string]any{"expires_at": want})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	created := decodeData[previewLinkResponse](t, raw)
	if !created.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at = %s, want %s", created.ExpiresAt, want)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE preview_links SET expires_at = now() - interval '1 second' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": created.Token}); status != http.StatusGone {
		t.Fatalf("expired link: %d %s, want 410", status, raw)
	}
}

func TestPreviewLinksFollowEntryAccess(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": "others-" + uuid.NewString()[:8], "lang": "en", "title": "Editor's"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	links := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String() + "/preview-links"
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if status, raw := apiRequest(t, app, method, links, author, nil); status != http.StatusForbidden {
			t.Fatalf("%s by another author: %d %s, want 403", method, status, raw)
		}
	}
	if status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+uuid.NewString()+"/preview-links", editor, nil); status != http.StatusNotFound {
		t.Fatalf("missing entry: %d, want 404", status)
	}
}

func TestCreatingPreviewLinkNeedsPublishRightsOrAuthorship(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	contributor := tokenFor(t, pool, "contributor")
	otherContributor := tokenFor(t, pool, "contributor")
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", contributor,
		map[string]any{"type": "post", "slug": "mine-" + uuid.NewString()[:8], "lang": "en", "title": "Contributor's draft"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	links := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String() + "/preview-links"

	if status, raw := apiRequest(t, app, http.MethodPost, links, contributor, nil); status != http.StatusCreated {
		t.Fatalf("contributor previewing own draft: %d %s, want 201", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, links, otherContributor, nil); status != http.StatusForbidden {
		t.Fatalf("another contributor previewing the draft: %d %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, links, contributor, nil); status != http.StatusOK {
		t.Fatalf("contributor listing own entry's links: %d %s, want 200", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, links, editor, nil); status != http.StatusCreated {
		t.Fatalf("editor sharing the draft: %d %s, want 201", status, raw)
	}
}

// scopedToken issues an OAuth access token for a new user of the role that
// carries only the given scope.
func scopedToken(t *testing.T, pool *pgxpool.Pool, role auth.Role, scope auth.Capability) (string, uuid.UUID) {
	t.Helper()
	id := testdb.User(t, pool, string(role))
	clientID := "preview-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Preview', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	store := auth.NewStore(pool)
	code, err := store.CreateAuthorizationCode(t.Context(), &auth.User{ID: id, Role: role}, uuid.Nil, clientID, redirectURI, []string{string(scope)}, base64.RawURLEncoding.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	grant, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatal(err)
	}
	return grant.AccessToken, id
}

func TestCreatingPreviewLinkFollowsTokenScopes(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	newDraft := func(token string) string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
			map[string]any{"type": "post", "slug": "scoped-" + uuid.NewString()[:8], "lang": "en", "title": "Draft"})
		if status != http.StatusCreated {
			t.Fatalf("create: %d %s", status, raw)
		}
		return "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String() + "/preview-links"
	}

	publishOnly, authorID := scopedToken(t, pool, auth.RoleAuthor, auth.CapEntriesPublishOwn)
	fullAccess, _, err := auth.NewStore(pool).CreateToken(t.Context(), authorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, newDraft(fullAccess), publishOnly, nil); status != http.StatusCreated {
		t.Fatalf("publish-only token on own entry: %d %s, want 201", status, raw)
	}

	editOnly, _ := scopedToken(t, pool, auth.RoleAuthor, auth.CapEntriesEditOwn)
	if status, raw := apiRequest(t, app, http.MethodPost, newDraft(editor), editOnly, nil); status != http.StatusForbidden {
		t.Fatalf("edit-only token on someone else's entry: %d %s, want 403", status, raw)
	}

	editAny, editorID := scopedToken(t, pool, auth.RoleEditor, auth.CapEntriesEditAny)
	editorFull, _, err := auth.NewStore(pool).CreateToken(t.Context(), editorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, newDraft(editorFull), editAny, nil); status != http.StatusCreated {
		t.Fatalf("edit-any token on own entry: %d %s, want 201", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, newDraft(editor), editAny, nil); status != http.StatusForbidden {
		t.Fatalf("edit-any token on someone else's entry: %d %s, want 403", status, raw)
	}
}

// A share link shows every later edit, so it must not outlive its creator's
// right to share the entry. The lists say so.
func TestPreviewLinkEndsWithItsCreatorsAccess(t *testing.T) {
	app, pool := testApp(t)
	store := auth.NewStore(pool)
	testdb.User(t, pool, "administrator")
	reader := tokenFor(t, pool, "administrator")
	tests := []struct {
		name string
		role auth.Role
		end  func(creator, entry uuid.UUID) error
		want int
	}{
		{"deactivated", auth.RoleEditor, func(creator, _ uuid.UUID) error {
			_, err := store.DeactivateUser(t.Context(), creator)
			return err
		}, http.StatusNotFound},
		{"deleted", auth.RoleEditor, func(creator, _ uuid.UUID) error { _, err := store.DeleteUser(t.Context(), creator); return err }, http.StatusNotFound},
		{"demoted", auth.RoleEditor, func(creator, _ uuid.UUID) error {
			_, err := store.UpdateUserRole(t.Context(), creator, auth.RoleAuthor)
			return err
		}, http.StatusNotFound},
		{"entry given to someone else", auth.RoleAuthor, func(_, entry uuid.UUID) error {
			_, err := pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, entry, testdb.User(t, pool, "author"))
			return err
		}, http.StatusNotFound},
		{"publishing withdrawn from the entry's author", auth.RoleAuthor, func(creator, _ uuid.UUID) error {
			_, err := pool.Exec(t.Context(), `UPDATE users SET can_publish = false WHERE id = $1`, creator)
			return err
		}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			creator := testdb.User(t, pool, string(tt.role))
			owner := tokenFor(t, pool, "author")
			if tt.role == auth.RoleAuthor {
				var err error
				owner, _, err = store.CreateToken(t.Context(), creator, "test", nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", owner,
				map[string]any{"type": "post", "slug": "ends-" + uuid.NewString()[:8], "lang": "en", "title": "Unpublished"})
			if status != http.StatusCreated {
				t.Fatalf("create entry: %d %s", status, raw)
			}
			entry := decodeData[content.Entry](t, raw).ID
			// Create takes the same credential-free user a browser session resolves to.
			_, previewToken, err := previews.NewStore(pool).Create(t.Context(), entry, &auth.User{ID: creator, Role: tt.role}, nil)
			if err != nil {
				t.Fatalf("create link: %v", err)
			}
			open := func() (int, []byte) {
				return apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": previewToken})
			}
			if status, body := open(); status != http.StatusOK {
				t.Fatalf("open before: %d %s, want 200", status, body)
			}
			if err := tt.end(creator, entry); err != nil {
				t.Fatal(err)
			}
			if status, body := open(); status != tt.want {
				t.Errorf("open after: %d %s, want %d", status, body, tt.want)
			}

			release := uuid.New()
			for _, sql := range []string{
				`INSERT INTO releases (id, name) VALUES ($1, 'Release')`,
				`INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, release_status)
					SELECT $1, id, 'new', version, 1, type, lang, title, slug, body, seo, 'open' FROM entries WHERE id = '` + entry.String() + `'`,
				`INSERT INTO preview_links (id, release_id, token_hash, created_by, expires_at)
					SELECT gen_random_uuid(), $1::uuid, decode(md5($1::uuid::text), 'hex'), created_by, expires_at FROM preview_links WHERE entry_id = '` + entry.String() + `'`,
			} {
				if _, err := pool.Exec(t.Context(), sql, release); err != nil {
					t.Fatal(err)
				}
			}
			listed := map[int]string{http.StatusOK: "active", http.StatusNotFound: "suspended"}[tt.want]
			for _, path := range []string{"/api/v1/admin/entries/" + entry.String(), "/api/v1/admin/releases/" + release.String()} {
				status, raw := apiRequest(t, app, http.MethodGet, path+"/preview-links", reader, nil)
				if status != http.StatusOK {
					t.Fatalf("list links: %d %s", status, raw)
				}
				if links := decodeData[[]previews.Link](t, raw); len(links) != 1 || links[0].Status != listed {
					t.Errorf("%s links = %+v, want one listed as %s", path, links, listed)
				}
			}
		})
	}
}
