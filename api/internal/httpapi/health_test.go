package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func getReadyz(t *testing.T, pool *pgxpool.Pool) (int, string, string) {
	t.Helper()
	app := httpapi.New(httpapi.Deps{Pool: pool})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close response: %v", err)
	}
	return resp.StatusCode, resp.Header.Get("Cache-Control"), string(raw)
}

func TestReadyzReady(t *testing.T) {
	status, cacheControl, body := getReadyz(t, testdb.Open(t))
	if status != http.StatusOK || body != `{"status":"ready"}` {
		t.Fatalf("GET /readyz = %d %s, want 200 ready", status, body)
	}
	if cacheControl != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cacheControl)
	}
}

// The exact body also proves the pool's connection error is not passed on.
func TestReadyzUnavailableWhenDatabaseIsDown(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://cms:cms@127.0.0.1:1/cms?sslmode=disable")
	if err != nil {
		t.Fatalf("open closed-port pool: %v", err)
	}
	defer pool.Close()

	status, cacheControl, body := getReadyz(t, pool)
	if status != http.StatusServiceUnavailable || body != `{"status":"unavailable"}` {
		t.Fatalf("GET /readyz = %d %s, want 503 unavailable", status, body)
	}
	if cacheControl != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cacheControl)
	}
}
