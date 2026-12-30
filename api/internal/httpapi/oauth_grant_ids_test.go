package httpapi_test

import (
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// connectedApp signs a person in and returns their cookie and a way to give an
// app with any client id access to their account.
func connectedApp(t *testing.T, app *fiber.App, pool *pgxpool.Pool) (*http.Cookie, func(clientID string)) {
	t.Helper()
	const email = "oauth-ids@example.test"
	personWithPassword(t, pool, email)
	cookie := sessionCookie(t, login(t, app, email, sessionPassword))
	return cookie, func(clientID string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'App', '{https://agent.example/callback}') ON CONFLICT (client_id) DO NOTHING`, clientID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_refresh_tokens (token_hash, client_id, user_id, scopes, family_id, expires_at)
			SELECT sha256(convert_to($1, 'UTF8')), $1, id, '{entries:read}', gen_random_uuid(), now() + interval '1 day' FROM users WHERE email = $2`, clientID, email); err != nil {
			t.Fatal(err)
		}
	}
}

func connectedClientIDs(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT client_id FROM oauth_refresh_tokens ORDER BY client_id COLLATE "C"`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestRevokingAnAppWithAnEncodedClientID(t *testing.T) {
	app, pool := newApp(t)
	cookie, connect := connectedApp(t, app, pool)
	connect("kept")
	for _, tc := range []struct{ id, sent string }{
		{"plain-id", "plain-id"},
		{"a/b", "a%2Fb"},
		{"https://app.example/c", "https%3A%2F%2Fapp.example%2Fc"},
		{"urn:app:x", "urn%3Aapp%3Ax"},
		{"my app", "my%20app"},
		{"50%off", "50%25off"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			connect(tc.id)
			resp, body := browserRequest(t, app, http.MethodDelete, "/api/v1/admin/oauth/grants/"+tc.sent, "", cookie)
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("revoke = %d %s, want 204", resp.StatusCode, body)
			}
			if got, want := connectedClientIDs(t, pool), []string{"kept"}; !slices.Equal(got, want) {
				t.Fatalf("connected = %q, want %q", got, want)
			}
			if row := auditRows(t, pool)[0]; row.Action != "tokens.oauth_grant_revoke" || row.ObjectID != tc.id {
				t.Fatalf("audit row = %s of %q, want tokens.oauth_grant_revoke of %q", row.Action, row.ObjectID, tc.id)
			}
		})
	}
}

// A client id that itself reads like an escape is decoded once, so revoking it
// leaves the app whose id it would decode to.
func TestRevokingAnAppDecodesItsClientIDOnce(t *testing.T) {
	app, pool := newApp(t)
	cookie, connect := connectedApp(t, app, pool)
	connect("a/b")
	connect("a%2Fb")
	resp, body := browserRequest(t, app, http.MethodDelete, "/api/v1/admin/oauth/grants/a%252Fb", "", cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d %s, want 204", resp.StatusCode, body)
	}
	if got, want := connectedClientIDs(t, pool), []string{"a/b"}; !slices.Equal(got, want) {
		t.Fatalf("connected = %q, want %q", got, want)
	}
}

func TestRevokingAnAppRefusesAMalformedEscape(t *testing.T) {
	app, _ := newApp(t)
	req, err := http.NewRequest(http.MethodDelete, "http://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Opaque sends the path as written; a URL can't hold a broken escape.
	req.URL.Opaque = "/api/v1/admin/oauth/grants/%zz"
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("revoke = %d %s, want 400", resp.StatusCode, body)
	}
}
