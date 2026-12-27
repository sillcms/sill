package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/previews"
	"gocms/api/internal/testdb"
)

type previewOAuth struct {
	accessToken  string
	refreshToken string
	clientID     string
}

func previewOAuthGrant(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, role auth.Role, scopes ...auth.Capability) previewOAuth {
	t.Helper()
	clientID := "preview-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Preview', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	names := make([]string, len(scopes))
	for i, scope := range scopes {
		names[i] = string(scope)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	store := auth.NewStore(pool)
	code, err := store.CreateAuthorizationCode(t.Context(), &auth.User{ID: userID, Role: role}, uuid.Nil, clientID, redirectURI, names, base64.RawURLEncoding.EncodeToString(digest[:]))
	if err != nil {
		t.Fatalf("create OAuth code: %v", err)
	}
	grant, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatalf("exchange OAuth code: %v", err)
	}
	return previewOAuth{accessToken: grant.AccessToken, refreshToken: grant.RefreshToken, clientID: clientID}
}

func previewTargets(t *testing.T, app *fiber.App, pool *pgxpool.Pool, creatorID uuid.UUID) (uuid.UUID, uuid.UUID) {
	t.Helper()
	entry := createReleaseEntry(t, pool, &auth.User{ID: creatorID, Role: auth.RoleEditor}, "post", "credential-"+uuid.NewString()[:8], "Credential draft")
	owner := opsUser(t, pool, "editor")
	release := releaseByPOST(t, app, owner.token, "Credential release")
	addToRelease(t, app, owner.token, release.ID, entry.ID, http.StatusOK)
	return entry.ID, release.ID
}

func createEntryLink(t *testing.T, app *fiber.App, token string, entryID uuid.UUID) releaseLinkResponse {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+entryID.String()+"/preview-links", token, nil)
	if status != http.StatusCreated {
		t.Fatalf("create entry link = %d %s, want 201", status, raw)
	}
	return decodeData[releaseLinkResponse](t, raw)
}

func createBothLinks(t *testing.T, app *fiber.App, token string, entryID, releaseID uuid.UUID) (releaseLinkResponse, releaseLinkResponse) {
	t.Helper()
	return createEntryLink(t, app, token, entryID), createReleaseLink(t, app, token, releaseID)
}

func expectOpen(t *testing.T, app *fiber.App, token string, want int) {
	t.Helper()
	if status, raw := openReleaseLink(t, app, token); status != want {
		t.Errorf("open = %d %s, want %d", status, raw, want)
	}
}

func expectSuspended(t *testing.T, app *fiber.App, reader opsCaller, path string, linkID uuid.UUID) {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodGet, path+"/preview-links", reader.token, nil)
	if status != http.StatusOK {
		t.Fatalf("list %s = %d %s, want 200", path, status, raw)
	}
	list := decodeData[[]previews.Link](t, raw)
	if len(list) != 1 || list[0].ID != linkID || list[0].Status != "suspended" {
		t.Errorf("%s links = %+v, want only %s suspended", path, list, linkID)
	}
}

func TestPreviewLinksEndWithTheirAPIToken(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	reader := opsUser(t, pool, "administrator")
	for _, tc := range []struct {
		name   string
		scoped bool
		end    string
	}{
		{name: "token row deleted", end: "delete"},
		{name: "token revoked", end: "revoke"},
		{name: "token expired", end: "expire"},
		{name: "scoped token revoked", scoped: true, end: "revoke"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := testdb.User(t, pool, "editor")
			var plaintext string
			var meta auth.Token
			var err error
			if tc.scoped {
				plaintext, meta, err = store.IssueToken(t.Context(), userID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{
					string(auth.CapEntriesRead), string(auth.CapEntriesEditOwn), string(auth.CapEntriesPublishOwn),
				}})
			} else {
				plaintext, meta, err = store.CreateToken(t.Context(), userID, "test", nil)
			}
			if err != nil {
				t.Fatalf("issue API token: %v", err)
			}
			entryID, releaseID := previewTargets(t, app, pool, userID)
			entryLink, releaseLink := createBothLinks(t, app, plaintext, entryID, releaseID)
			expectOpen(t, app, entryLink.Token, http.StatusOK)
			expectOpen(t, app, releaseLink.Token, http.StatusOK)

			switch tc.end {
			case "delete":
				if _, err := pool.Exec(t.Context(), `DELETE FROM api_tokens WHERE id = $1`, meta.ID); err != nil {
					t.Fatalf("delete API token row: %v", err)
				}
			case "revoke":
				if _, err := store.RevokeToken(t.Context(), userID, meta.ID); err != nil {
					t.Fatalf("revoke API token: %v", err)
				}
			case "expire":
				if _, err := pool.Exec(t.Context(), `UPDATE api_tokens SET expires_at = now() - interval '1 second' WHERE id = $1`, meta.ID); err != nil {
					t.Fatalf("expire API token: %v", err)
				}
			}

			expectOpen(t, app, entryLink.Token, http.StatusGone)
			expectOpen(t, app, releaseLink.Token, http.StatusGone)
			expectSuspended(t, app, reader, "/api/v1/admin/entries/"+entryID.String(), entryLink.ID)
			expectSuspended(t, app, reader, "/api/v1/admin/releases/"+releaseID.String(), releaseLink.ID)
		})
	}
}

func TestPreviewLinksEndAtTheTokenLifetime(t *testing.T) {
	app, pool := newApp(t, func(deps *httpapi.Deps) {
		deps.Auth.MaxTokenLifetime = time.Hour
		deps.Previews.MaxTokenLifetime = time.Hour
	})
	reader := opsUser(t, pool, "administrator")
	userID := testdb.User(t, pool, "editor")
	store := auth.NewStore(pool)
	plaintext, meta, err := store.CreateToken(t.Context(), userID, "test", nil)
	if err != nil {
		t.Fatalf("issue API token: %v", err)
	}
	entryID, releaseID := previewTargets(t, app, pool, userID)
	entryLink, releaseLink := createBothLinks(t, app, plaintext, entryID, releaseID)
	expectOpen(t, app, entryLink.Token, http.StatusOK)
	expectOpen(t, app, releaseLink.Token, http.StatusOK)

	if _, err := pool.Exec(t.Context(), `UPDATE api_tokens SET created_at = now() - interval '2 hours' WHERE id = $1`, meta.ID); err != nil {
		t.Fatalf("age API token: %v", err)
	}
	expectOpen(t, app, entryLink.Token, http.StatusGone)
	expectOpen(t, app, releaseLink.Token, http.StatusGone)
	expectSuspended(t, app, reader, "/api/v1/admin/entries/"+entryID.String(), entryLink.ID)
	expectSuspended(t, app, reader, "/api/v1/admin/releases/"+releaseID.String(), releaseLink.ID)
}

func TestPreviewLinksFollowTheirOAuthGrant(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, store *auth.Store, userID uuid.UUID, grant previewOAuth)
	}{
		{"access withdrawn", func(t *testing.T, store *auth.Store, userID uuid.UUID, grant previewOAuth) {
			t.Helper()
			if err := store.RevokeOAuthGrant(t.Context(), userID, grant.clientID); err != nil {
				t.Fatalf("withdraw OAuth grant: %v", err)
			}
		}},
		{"first refresh token replayed", func(t *testing.T, store *auth.Store, _ uuid.UUID, grant previewOAuth) {
			t.Helper()
			if _, err := store.RotateRefreshToken(t.Context(), grant.refreshToken, grant.clientID); !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("replayed OAuth refresh token error = %v, want invalid token", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := newApp(t)
			store := auth.NewStore(pool)
			reader := opsUser(t, pool, "administrator")
			userID := testdb.User(t, pool, "editor")
			grant := previewOAuthGrant(t, pool, userID, auth.RoleEditor,
				auth.CapEntriesRead, auth.CapEntriesEditOwn, auth.CapEntriesPublishOwn)
			entryID, releaseID := previewTargets(t, app, pool, userID)
			entryLink, releaseLink := createBothLinks(t, app, grant.accessToken, entryID, releaseID)

			expectOpen(t, app, entryLink.Token, http.StatusOK)
			expectOpen(t, app, releaseLink.Token, http.StatusOK)
			if _, err := pool.Exec(t.Context(), `UPDATE oauth_access_tokens SET expires_at = now() - interval '1 second' WHERE user_id = $1 AND client_id = $2`, userID, grant.clientID); err != nil {
				t.Fatalf("expire OAuth access token: %v", err)
			}
			expectOpen(t, app, entryLink.Token, http.StatusOK)
			expectOpen(t, app, releaseLink.Token, http.StatusOK)
			if _, err := store.RotateRefreshToken(t.Context(), grant.refreshToken, grant.clientID); err != nil {
				t.Fatalf("rotate OAuth refresh token: %v", err)
			}
			expectOpen(t, app, entryLink.Token, http.StatusOK)
			expectOpen(t, app, releaseLink.Token, http.StatusOK)

			tc.end(t, store, userID, grant)
			expectOpen(t, app, entryLink.Token, http.StatusGone)
			expectOpen(t, app, releaseLink.Token, http.StatusGone)
			expectSuspended(t, app, reader, "/api/v1/admin/entries/"+entryID.String(), entryLink.ID)
			expectSuspended(t, app, reader, "/api/v1/admin/releases/"+releaseID.String(), releaseLink.ID)
		})
	}
}

func TestPreviewLinksEndWithAnExpiredOAuthGrant(t *testing.T) {
	app, pool := newApp(t)
	reader := opsUser(t, pool, "administrator")
	userID := testdb.User(t, pool, "editor")
	grant := previewOAuthGrant(t, pool, userID, auth.RoleEditor,
		auth.CapEntriesRead, auth.CapEntriesEditOwn, auth.CapEntriesPublishOwn)
	entryID, releaseID := previewTargets(t, app, pool, userID)
	entryLink, releaseLink := createBothLinks(t, app, grant.accessToken, entryID, releaseID)
	expectOpen(t, app, entryLink.Token, http.StatusOK)
	expectOpen(t, app, releaseLink.Token, http.StatusOK)

	if _, err := pool.Exec(t.Context(), `UPDATE oauth_refresh_tokens SET expires_at = now() - interval '1 second' WHERE user_id = $1 AND client_id = $2`, userID, grant.clientID); err != nil {
		t.Fatalf("expire OAuth grant: %v", err)
	}
	expectOpen(t, app, entryLink.Token, http.StatusGone)
	expectOpen(t, app, releaseLink.Token, http.StatusGone)
	expectSuspended(t, app, reader, "/api/v1/admin/entries/"+entryID.String(), entryLink.ID)
	expectSuspended(t, app, reader, "/api/v1/admin/releases/"+releaseID.String(), releaseLink.ID)
}

func TestSessionMadePreviewLinksOpenAfterSignOut(t *testing.T) {
	app, pool := newApp(t)
	userID, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	entryID, releaseID := previewTargets(t, app, pool, userID)

	status, raw := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries/"+entryID.String()+"/preview-links", session, "")
	if status != http.StatusCreated {
		t.Fatalf("create entry link in a session = %d %s, want 201", status, raw)
	}
	entryLink := dataOf[releaseLinkResponse](t, raw)
	status, raw = cookieCall(t, app, http.MethodPost, "/api/v1/admin/releases/"+releaseID.String()+"/preview", session, "")
	if status != http.StatusCreated {
		t.Fatalf("create release link in a session = %d %s, want 201", status, raw)
	}
	releaseLink := dataOf[releaseLinkResponse](t, raw)
	if status, raw = cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session", session, ""); status != http.StatusNoContent {
		t.Fatalf("sign out = %d %s, want 204", status, raw)
	}
	expectOpen(t, app, entryLink.Token, http.StatusOK)
	expectOpen(t, app, releaseLink.Token, http.StatusOK)
}

func TestScopedTokenListsAndTurnsOffItsReleaseLink(t *testing.T) {
	app, pool := newApp(t)
	creatorID := testdb.User(t, pool, "editor")
	scoped := scopedToken(t, pool, creatorID, auth.CapEntriesRead, auth.CapEntriesEditOwn, auth.CapEntriesPublishOwn)
	entryID, releaseID := previewTargets(t, app, pool, creatorID)
	createEntryLink(t, app, scoped, entryID)
	link := createReleaseLink(t, app, scoped, releaseID)

	base := "/api/v1/admin/releases/" + releaseID.String() + "/preview-links"
	status, raw := opsJSON(t, app, http.MethodGet, base, scoped, nil)
	if status != http.StatusOK {
		t.Fatalf("list with the scoped token = %d %s, want 200", status, raw)
	}
	list := decodeData[[]previews.Link](t, raw)
	if len(list) != 1 || list[0].ID != link.ID {
		t.Fatalf("scoped token's list = %+v, want only its release link", list)
	}
	status, raw = opsJSON(t, app, http.MethodDelete, base+"/"+link.ID.String(), scoped, nil)
	if status != http.StatusOK || decodeData[previews.Link](t, raw).Status != "revoked" {
		t.Fatalf("turn off with the scoped token = %d %s, want 200 revoked", status, raw)
	}
	expectOpen(t, app, link.Token, http.StatusGone)
}
