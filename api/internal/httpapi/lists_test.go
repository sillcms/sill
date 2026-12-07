package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAdminListsClampLimitAndOffset(t *testing.T) {
	app, pool := newApp(t)
	for _, seed := range []string{
		`INSERT INTO entries (id, type, slug, lang, translation_group, title)
			SELECT gen_random_uuid(), 'post', 'post-' || n, 'en', gen_random_uuid(), 'Post ' || n FROM generate_series(1, 120) AS n`,
		`INSERT INTO users (id, email, name, role)
			SELECT gen_random_uuid(), 'user-' || n || '@example.test', 'User', 'author' FROM generate_series(1, 120) AS n`,
		`INSERT INTO redirects (id, source_path, target, status)
			SELECT gen_random_uuid(), '/old-' || n, '/new', 301 FROM generate_series(1, 120) AS n`,
	} {
		if _, err := pool.Exec(t.Context(), seed); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	count := func(path string) int {
		t.Helper()
		status, body := request(t, app, http.MethodGet, path, adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d body %s", path, status, body)
		}
		var out struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return len(out.Data)
	}
	for _, list := range []string{"entries", "users", "redirects"} {
		base := "/api/v1/admin/" + list
		if got := count(base); got != 50 {
			t.Errorf("%s default = %d rows, want 50", list, got)
		}
		if got := count(base + "?limit=1000"); got != 100 {
			t.Errorf("%s limit=1000 = %d rows, want 100", list, got)
		}
		if got := count(base + "?limit=100&offset=100"); got < 1 || got > 21 {
			t.Errorf("%s offset=100 = %d rows, want the remainder", list, got)
		}
		if status, _ := request(t, app, http.MethodGet, base+"?offset=-1", adminToken, ""); status != http.StatusBadRequest {
			t.Errorf("%s offset=-1 status = %d, want 400", list, status)
		}
	}
}
