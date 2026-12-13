package httpapi_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func TestOAuthTokenDatabaseErrorIsServerError(t *testing.T) {
	pool := testdb.Open(t)
	app := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example", Auth: auth.NewStore(pool)})
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	refresh := func() (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=refresh_token&client_id=agent&refresh_token=unknown"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("POST /oauth/token: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read token response: %v", err)
		}
		return resp.StatusCode, string(body)
	}

	if status, body := refresh(); status != http.StatusBadRequest || body != `{"error":"invalid_grant"}` {
		t.Fatalf("unknown refresh token = %d %s, want 400 invalid_grant", status, body)
	}
	pool.Close()
	if status, body := refresh(); status != http.StatusInternalServerError || body != `{"error":"server_error"}` {
		t.Fatalf("refresh with database down = %d %s, want 500 server_error", status, body)
	}
	if got := strings.Count(logs.String(), `"msg":"oauth token request failed"`); got != 1 {
		t.Fatalf("token failure log lines = %d, want 1:\n%s", got, logs.String())
	}
}
