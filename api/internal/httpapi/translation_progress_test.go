package httpapi

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestTranslationProgressEndpoint(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	para := func(text string) map[string]any {
		return map[string]any{"_type": "block", "children": []any{map[string]any{"_type": "span", "text": text}}}
	}
	tok := uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, map[string]any{"type": "post",
		"slug": "progress-source-" + tok, "lang": "en", "title": "Source", "body": []any{para("One"), para("Two")}})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor, map[string]any{"type": "post",
		"slug": "progress-de-" + tok, "lang": "de", "title": "Quelle", "body": []any{para("Eins")},
		"translation_group": source.TranslationGroup.String()})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+translated.ID.String()+"/translation/progress", editor, nil)
	if status != http.StatusOK {
		t.Fatalf("progress: %d %s", status, raw)
	}
	a := decodeData[content.TranslationAlignment](t, raw)
	if a.SourceEntryID != source.ID || a.ParagraphsTranslated != 1 || a.ParagraphsTotal != 2 || a.ChangedBlocks == nil {
		t.Fatalf("progress = %+v, want source %s, 1 of 2, no changes", a, source.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+source.ID.String()+"/translation/progress", editor, nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("progress on the source: %d %s, want 422", status, raw)
	}
}
