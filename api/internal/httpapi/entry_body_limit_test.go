package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gocms/api/internal/content"
)

func TestEntryBodyByteLimitOnTheAPI(t *testing.T) {
	app, _ := newApp(t)
	status, out := request(t, app, "POST", "/api/v1/admin/entries", adminToken, `{"type":"post","lang":"en","slug":"big","title":"T","body":`+paddedBody(content.MaxBodyBytes+1)+`}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(out), "2 MiB") || !strings.Contains(string(out), `"field":"body"`) {
		t.Fatalf("create over the body limit = %d %.300s, want a 422 on body naming 2 MiB", status, out)
	}
	status, out = request(t, app, "POST", "/api/v1/admin/entries", adminToken, `{"type":"post","lang":"en","slug":"small","title":"T"}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, out)
	}
	var created struct {
		Data content.Entry `json:"data"`
	}
	if err := json.Unmarshal(out, &created); err != nil {
		t.Fatal(err)
	}
	save := func(query string, size int) (int, string) {
		req := httptest.NewRequest("PUT", "/api/v1/admin/entries/"+created.Data.ID.String()+query,
			strings.NewReader(`{"type":"post","lang":"en","slug":"small","title":"T","body":`+paddedBody(size)+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("If-Match", fmt.Sprintf("%q", fmt.Sprint(created.Data.Version)))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	for _, query := range []string{"", "?autosave=1"} {
		if status, out := save(query, content.MaxBodyBytes+1); status != http.StatusUnprocessableEntity {
			t.Fatalf("save%s over the body limit = %d %.300s, want 422", query, status, out)
		}
	}
	if status, out := save("", content.MaxBodyBytes); status != http.StatusOK {
		t.Fatalf("save at the body limit = %d %.300s, want 200", status, out)
	}
}

// paddedBody is a valid entry body of exactly n bytes.
func paddedBody(n int) string {
	const head, tail = `[{"_type":"block","children":[],"pad":"`, `"}]`
	return head + strings.Repeat("x", n-len(head)-len(tail)) + tail
}
