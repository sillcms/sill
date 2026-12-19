package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestEntryAIUsageThroughAPI(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "ai-usage-" + uuid.NewString()[:8]
	body := map[string]any{"type": "post", "slug": slug, "lang": "en", "title": "AI usage",
		"seo": map[string]any{"ai_usage": map[string]any{"ai_train": "maybe"}}}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, body)
	if status != http.StatusBadRequest {
		t.Fatalf("create with ai_train \"maybe\" = %d %s, want 400", status, raw)
	}
	var problem struct {
		Code   string `json:"code"`
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil || problem.Code != "validation" || len(problem.Errors) != 1 || problem.Errors[0].Field != "seo.ai_usage" {
		t.Fatalf("problem = %s, want a validation problem on seo.ai_usage", raw)
	}

	body["seo"] = map[string]any{"canonical": "relative", "ai_usage": nil}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, body); status != http.StatusBadRequest {
		t.Fatalf("create with canonical error and ai_usage null = %d %s, want 400", status, raw)
	}
	body["seo"] = map[string]any{"canonical": "relative"}
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, body); status != http.StatusUnprocessableEntity {
		t.Fatalf("create with canonical error only = %d %s, want 422", status, raw)
	}
	body["seo"] = map[string]any{"ai_usage": map[string]any{strings.Repeat("x", 500): true}}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, body)
	if status != http.StatusBadRequest || strings.Contains(string(raw), "xxxx") {
		t.Fatalf("create with a long unknown key = %d %s, want 400 without the key echoed", status, raw)
	}

	body["seo"] = map[string]any{"ai_usage": map[string]any{"ai_train": false}}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, body)
	if status != http.StatusCreated {
		t.Fatalf("create with ai_train false = %d %s, want 201", status, raw)
	}
	path := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String()

	body["seo"] = map[string]any{"ai_usage": map[string]any{"search": nil}}
	if resp := putWithVersion(t, app, path, editor, `"1"`, body); resp.status != http.StatusBadRequest {
		t.Fatalf("update with search null = %d %s, want 400", resp.status, resp.body)
	}

	status, raw = apiRequest(t, app, http.MethodPost, path+"/status", editor, map[string]any{"status": "published"})
	if status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/en/"+slug, "public-token-123456", nil)
	if status != http.StatusOK {
		t.Fatalf("public entry = %d %s", status, raw)
	}
	type publicEntry struct {
		SEO struct {
			AIUsage map[string]any `json:"ai_usage"`
		} `json:"seo"`
	}
	public := decodeData[publicEntry](t, raw)
	if got, ok := public.SEO.AIUsage["ai_train"].(bool); !ok || got || len(public.SEO.AIUsage) != 1 {
		t.Fatalf("public seo.ai_usage = %#v, want {ai_train: false}", public.SEO.AIUsage)
	}
}
