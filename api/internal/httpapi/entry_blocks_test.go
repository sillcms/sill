package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestEntryPutRejectsInvalidBlockWithPath(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "blocks-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Blocks"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	path := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String()
	body := []any{
		map[string]any{"_type": "divider"},
		map[string]any{"_type": "table", "rows": []any{map[string]any{"cells": []any{"ok", 2}}}},
	}

	for _, target := range []string{path, path + "?autosave=1"} {
		resp := putWithVersion(t, app, target, editor, `"1"`,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Blocks", "body": body})
		if resp.status != http.StatusUnprocessableEntity {
			t.Fatalf("PUT %s: %d %s, want 422", target, resp.status, resp.body)
		}
		var problem struct {
			Code   string `json:"code"`
			Errors []struct {
				Field     string `json:"field"`
				Path      string `json:"path"`
				BlockType string `json:"block_type"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(resp.body, &problem); err != nil {
			t.Fatal(err)
		}
		if problem.Code != "validation" || len(problem.Errors) != 1 ||
			problem.Errors[0].Field != "body" || problem.Errors[0].Path != "body[1].rows[0].cells" || problem.Errors[0].BlockType != "table" {
			t.Fatalf("PUT %s problem = %s, want body[1].rows[0].cells on a table block", target, resp.body)
		}
	}

	resp := putWithVersion(t, app, path, editor, `"1"`, map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Blocks",
		"body": []any{map[string]any{"_type": "button", "text": "Start", "href": "/start/"}}})
	if resp.status != http.StatusOK {
		t.Fatalf("valid button block: %d %s", resp.status, resp.body)
	}
}

func TestEntryPutStoresNullBodyAsEmpty(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	slug := "null-body-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Null body"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	path := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String()
	for i, target := range []string{path + "?autosave=1", path} {
		resp := putWithVersion(t, app, target, editor, `"`+strconv.Itoa(i+1)+`"`,
			map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Null body", "body": nil})
		if resp.status != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", target, resp.status, resp.body)
		}
		if body := string(decodeData[content.Entry](t, resp.body).Body); body != "[]" {
			t.Fatalf("PUT %s stored body %s, want []", target, body)
		}
	}
}
