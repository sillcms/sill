package httpapi

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

func TestNotFoundTriageAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	q := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	store := redirects.NewStore(pool, &testdb.Notifier{})
	popular, rare, other := "/popular-"+q+"/", "/rare-"+q+"/", "/other-"+q+"/"
	for path, hits := range map[string]int{popular: 3, rare: 1, other: 1} {
		for range hits {
			if _, err := store.RecordNotFound(ctx, redirects.NotFoundHit{Path: path, Referrer: "https://ref.example/a?b=c"}); err != nil {
				t.Fatalf("record %s: %v", path, err)
			}
		}
	}
	list := func(query string) []string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/not-found?q="+q+query, token, nil)
		if status != fiber.StatusOK {
			t.Fatalf("list%s status = %d body %s", query, status, raw)
		}
		paths := []string{}
		for _, nf := range decodeData[[]redirects.NotFound](t, raw) {
			paths = append(paths, nf.Path)
		}
		return paths
	}

	if got := list("&min_hits=2&from=2000-01-01&to=2999-12-31"); len(got) != 1 || got[0] != popular {
		t.Fatalf("filtered list = %v, want only %s", got, popular)
	}
	if got := list("&to=2000-01-01"); len(got) != 0 {
		t.Fatalf("list before 2000 = %v, want none", got)
	}
	for _, bad := range []string{"&min_hits=-1", "&from=yesterday", "&bots=maybe"} {
		if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/admin/not-found?q="+q+bad, token, nil); status != fiber.StatusBadRequest {
			t.Errorf("list%s status = %d, want 400", bad, status)
		}
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/not-found/"+url.PathEscape(rare)+"/ignore", token, nil)
	if status != fiber.StatusNoContent {
		t.Fatalf("ignore status = %d body %s, want 204", status, raw)
	}
	if status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/not-found/"+url.PathEscape("/never-"+q+"/")+"/ignore", token, nil); status != fiber.StatusNotFound {
		t.Fatalf("ignore unknown path status = %d, want 404", status)
	}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/not-found/ignore", token, map[string]any{"paths": []string{other}})
	if status != fiber.StatusOK || decodeData[map[string]int64](t, raw)["ignored"] != 1 {
		t.Fatalf("bulk ignore = %d %s, want 1 ignored", status, raw)
	}
	if status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/not-found/ignore", token, map[string]any{"paths": []string{}}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("empty bulk ignore status = %d, want 422", status)
	}
	if got := list(""); len(got) != 1 || got[0] != popular {
		t.Fatalf("list after ignoring = %v, want only %s", got, popular)
	}
	if got := list("&ignored=true"); len(got) != 2 {
		t.Fatalf("ignored list = %v, want both ignored paths", got)
	}

	status, raw, header := apiRequestHeader(t, app, http.MethodGet, "/api/v1/admin/not-found/export?q="+q, token, nil, nil)
	if status != fiber.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), "text/csv") {
		t.Fatalf("export = %d %q", status, header.Get("Content-Type"))
	}
	records, err := csv.NewReader(strings.NewReader(string(raw))).ReadAll()
	if err != nil {
		t.Fatalf("parse export: %v", err)
	}
	if len(records) != 2 || records[0][0] != "path" || records[1][0] != popular || records[1][1] != "3" || records[1][2] != "3" || records[1][5] != "https://ref.example/a" {
		t.Fatalf("export rows = %q", records)
	}

	if status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/not-found/seen", token, nil); status != fiber.StatusNoContent {
		t.Fatalf("mark seen status = %d, want 204", status)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/redirects/counts", token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("counts status = %d body %s", status, raw)
	}
	var redirectCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM redirects`).Scan(&redirectCount); err != nil {
		t.Fatalf("count redirects: %v", err)
	}
	if got := decodeData[redirects.TabCounts](t, raw); got != (redirects.TabCounts{Redirects: redirectCount}) {
		t.Fatalf("counts = %+v, want %d redirects and 0 new", got, redirectCount)
	}
}
