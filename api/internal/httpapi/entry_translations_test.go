package httpapi

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestEntryTranslationsEndpointListsActiveLanguages(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	for _, code := range []string{"de", "fr"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $1) ON CONFLICT (code) DO NOTHING`, code); err != nil {
			t.Fatalf("ensure %s language: %v", code, err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('qv', 'qv', false) ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure inactive language: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "translation-status-source-" + uuid.NewString()[:8], "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	if source.TranslationStatus != content.TranslationInProgress || source.SourceChanged {
		t.Fatalf("new entry translation fields = %q/%v, want in_progress/false", source.TranslationStatus, source.SourceChanged)
	}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "translation-status-de-" + uuid.NewString()[:8], "lang": "de", "title": "Übersetzung", "translation_group": source.TranslationGroup.String(), "translation_status": "needs_review"})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)
	if translated.TranslationStatus != content.TranslationNeedsReview {
		t.Fatalf("created translation_status = %q, want needs_review", translated.TranslationStatus)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+translated.ID.String()+"/translations", editor, nil)
	if status != http.StatusOK {
		t.Fatalf("translations status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]content.TranslationProgress](t, raw)
	byLang := map[string]content.TranslationProgress{}
	for _, item := range list {
		byLang[item.Lang] = item
	}
	if got := byLang["de"].TranslationStatus; got != content.TranslationNeedsReview {
		t.Fatalf("de translation_status = %q, want needs_review", got)
	}
	if byLang["de"].EntryID == nil || *byLang["de"].EntryID != translated.ID {
		t.Fatalf("de entry_id = %v, want %s", byLang["de"].EntryID, translated.ID)
	}
	if got := byLang["fr"].TranslationStatus; got != content.TranslationNotStarted {
		t.Fatalf("fr translation_status = %q, want not_started", got)
	}
	if byLang["fr"].EntryID != nil {
		t.Fatalf("fr entry_id = %v, want nil", byLang["fr"].EntryID)
	}
	if _, active := byLang["qv"]; active {
		t.Fatal("inactive language qv appeared in translation statuses")
	}
}

func TestStaleSaveAfterSourceFlagReturnsConflictAndKeepsFlag(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	tok := uuid.NewString()[:8]
	sourceSlug := "stale-flag-source-" + tok
	deSlug := "stale-flag-de-" + tok

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": sourceSlug, "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": deSlug, "lang": "de", "title": "Übersetzung", "translation_group": source.TranslationGroup.String(), "translation_status": "done"})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)
	staleVersion := translated.Version

	status, raw = putEntry(t, app, pool, source.ID, editor,
		map[string]any{"type": "post", "slug": sourceSlug, "lang": "en", "title": "Source changed"})
	if status != http.StatusOK {
		t.Fatalf("edit source: %d %s", status, raw)
	}

	resp := putWithVersion(t, app, "/api/v1/admin/entries/"+translated.ID.String(), editor, strconv.Quote(strconv.Itoa(staleVersion)),
		map[string]any{"type": "post", "slug": deSlug, "lang": "de", "title": "Übersetzung aktualisiert"})
	if resp.status != http.StatusConflict {
		t.Fatalf("stale translation save status = %d body %s, want 409", resp.status, resp.body)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+translated.ID.String(), editor, nil)
	if status != http.StatusOK {
		t.Fatalf("read translation: %d %s", status, raw)
	}
	if got := decodeData[content.Entry](t, raw); !got.SourceChanged {
		t.Fatal("stale translation save cleared source_changed")
	}
}

func TestEntryTranslationsRedactsForeignSiblings(t *testing.T) {
	app, pool := testApp(t)
	author := tokenFor(t, pool, "author")
	editor := tokenFor(t, pool, "editor")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	tok := uuid.NewString()[:8]

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", author,
		map[string]any{"type": "post", "slug": "redaction-source-" + tok, "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "redaction-de-" + tok, "lang": "de", "title": "Übersetzung", "translation_group": source.TranslationGroup.String(), "translation_status": "needs_review"})
	if status != http.StatusCreated {
		t.Fatalf("create foreign translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+translated.ID.String(), author, nil)
	if status != http.StatusForbidden {
		t.Fatalf("foreign entry status = %d body %s, want 403", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+translated.ID.String()+"/translations", author, nil)
	if status != http.StatusForbidden {
		t.Fatalf("foreign entry translations status = %d body %s, want 403", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+source.ID.String()+"/translations", author, nil)
	if status != http.StatusOK {
		t.Fatalf("translations status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]map[string]any](t, raw)
	byLang := map[string]map[string]any{}
	for _, item := range list {
		byLang[item["lang"].(string)] = item
	}
	de := byLang["de"]
	if exists, ok := de["entry_exists"].(bool); !ok || !exists {
		t.Fatalf("de entry_exists = %v, want true", de["entry_exists"])
	}
	for _, hidden := range []string{"entry_id", "translation_status", "source_changed"} {
		if _, leaked := de[hidden]; leaked {
			t.Fatalf("foreign sibling leaks %s: %s", hidden, raw)
		}
	}
	en := byLang["en"]
	if en["entry_id"] != source.ID.String() {
		t.Fatalf("own source entry_id = %v, want %s", en["entry_id"], source.ID)
	}
	if en["translation_status"] != content.TranslationInProgress {
		t.Fatalf("own source translation_status = %v, want in_progress", en["translation_status"])
	}
}
