package httpapi

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

type overviewGroup struct {
	TranslationGroup uuid.UUID                     `json:"translation_group"`
	Type             string                        `json:"type"`
	Languages        []translationProgressResponse `json:"languages"`
}

func overviewGroups(t *testing.T, raw []byte) map[uuid.UUID]overviewGroup {
	t.Helper()
	out := map[uuid.UUID]overviewGroup{}
	for _, g := range decodeData[[]overviewGroup](t, raw) {
		out[g.TranslationGroup] = g
	}
	return out
}

func languageState(g overviewGroup, lang string) (translationProgressResponse, bool) {
	for _, l := range g.Languages {
		if l.Lang == lang {
			return l, true
		}
	}
	return translationProgressResponse{}, false
}

func TestTranslationOverviewFiltersAndReportsSourceChange(t *testing.T) {
	app, pool := testApp(t)
	editorID := testdb.User(t, pool, "editor")
	editor, _, err := auth.NewStore(pool).CreateToken(t.Context(), editorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	var deName string
	if err := pool.QueryRow(t.Context(), `SELECT name FROM languages WHERE code = 'de'`).Scan(&deName); err != nil {
		t.Fatalf("read de language name: %v", err)
	}
	tok := uuid.NewString()[:8]

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "overview-source-" + tok, "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "overview-de-" + tok, "lang": "de", "title": "Quelle",
			"translation_group": source.TranslationGroup.String(), "translation_status": "done"})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": "overview-untranslated-" + tok, "lang": "en", "title": "Alone"})
	if status != http.StatusCreated {
		t.Fatalf("create untranslated: %d %s", status, raw)
	}
	alone := decodeData[content.Entry](t, raw)
	status, raw = putEntry(t, app, pool, source.ID, editor,
		map[string]any{"type": "post", "slug": "overview-source-" + tok, "lang": "en", "title": "Source changed"})
	if status != http.StatusOK {
		t.Fatalf("edit source: %d %s", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/translations?limit=100", editor, nil)
	if status != http.StatusOK {
		t.Fatalf("overview status = %d body %s, want 200", status, raw)
	}
	groups := overviewGroups(t, raw)
	pair, ok := groups[source.TranslationGroup]
	if !ok {
		t.Fatalf("overview misses the translated group: %s", raw)
	}
	if pair.Type != "post" {
		t.Fatalf("group type = %q, want post", pair.Type)
	}
	de, ok := languageState(pair, "de")
	if !ok {
		t.Fatalf("group has no de state: %+v", pair)
	}
	if de.Name != deName || de.EntryID == nil || *de.EntryID != translated.ID || de.Status != "draft" || de.Title != "Quelle" {
		t.Fatalf("de state = %+v, want %s draft entry %s titled Quelle", de, deName, translated.ID)
	}
	if de.SourceChanged == nil || !*de.SourceChanged || de.TranslationStatus != content.TranslationDone {
		t.Fatalf("de source_changed/status = %v/%q, want true/done", de.SourceChanged, de.TranslationStatus)
	}
	if de.SourceChangedBy == nil || de.SourceChangedBy.ID != editorID || de.SourceChangedAt == nil {
		t.Fatalf("de source_changed_by/at = %+v/%v, want editor %s and a time", de.SourceChangedBy, de.SourceChangedAt, editorID)
	}
	if de.Translator == nil || de.Translator.ID != editorID || de.UpdatedAt == nil {
		t.Fatalf("de translator/updated_at = %+v/%v, want editor %s and a time", de.Translator, de.UpdatedAt, editorID)
	}
	if en, _ := languageState(pair, "en"); en.Name != "English" || en.SourceChangedBy != nil {
		t.Fatalf("en state = %+v, want name English and no source_changed_by", en)
	}
	if missing, _ := languageState(groups[alone.TranslationGroup], "de"); missing.EntryExists || missing.TranslationStatus != content.TranslationNotStarted {
		t.Fatalf("untranslated de state = %+v, want not_started without entry", missing)
	}

	for _, tc := range []struct {
		query      string
		wantPair   bool
		wantAlone  bool
		wantStatus int
	}{
		{query: "missing=de", wantAlone: true, wantStatus: http.StatusOK},
		{query: "source_changed=true", wantPair: true, wantStatus: http.StatusOK},
		{query: "source_changed=false", wantAlone: true, wantStatus: http.StatusOK},
		{query: "type=page", wantAlone: true, wantStatus: http.StatusOK},
		{query: "type=post&missing=de", wantStatus: http.StatusOK},
		{query: "missing=zz", wantStatus: http.StatusUnprocessableEntity},
		{query: "source_changed=maybe", wantStatus: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.query, func(t *testing.T) {
			status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/translations?limit=100&"+tc.query, editor, nil)
			if status != tc.wantStatus {
				t.Fatalf("status = %d body %s, want %d", status, raw, tc.wantStatus)
			}
			if status != http.StatusOK {
				return
			}
			groups := overviewGroups(t, raw)
			if _, got := groups[source.TranslationGroup]; got != tc.wantPair {
				t.Fatalf("translated group listed = %v, want %v", got, tc.wantPair)
			}
			if _, got := groups[alone.TranslationGroup]; got != tc.wantAlone {
				t.Fatalf("untranslated group listed = %v, want %v", got, tc.wantAlone)
			}
		})
	}

	author := tokenFor(t, pool, "author")
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/translations", author, nil); status != http.StatusForbidden {
		t.Fatalf("author overview status = %d body %s, want 403", status, raw)
	}
}

func TestMarkTranslationUpToDateClearsFlagOnly(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	tok := uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "up-to-date-source-" + tok, "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "post", "slug": "up-to-date-de-" + tok, "lang": "de", "title": "Quelle",
			"translation_group": source.TranslationGroup.String(), "translation_status": "needs_review"})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	translated := decodeData[content.Entry](t, raw)
	status, raw = putEntry(t, app, pool, source.ID, editor,
		map[string]any{"type": "post", "slug": "up-to-date-source-" + tok, "lang": "en", "title": "Source changed"})
	if status != http.StatusOK {
		t.Fatalf("edit source: %d %s", status, raw)
	}
	path := "/api/v1/admin/entries/" + translated.ID.String() + "/translation/up-to-date"
	if status, raw := apiRequest(t, app, http.MethodPost, path, author, nil); status != http.StatusForbidden {
		t.Fatalf("foreign author status = %d body %s, want 403", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPost, path, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("mark up to date status = %d body %s, want 200", status, raw)
	}
	got := decodeData[content.Entry](t, raw)
	if got.SourceChanged {
		t.Fatal("source_changed still true after marking up to date")
	}
	if got.TranslationStatus != content.TranslationNeedsReview {
		t.Fatalf("translation_status = %q, want needs_review kept", got.TranslationStatus)
	}
	if got.Version <= translated.Version+1 {
		t.Fatalf("version = %d, want above %d (flagged, then cleared)", got.Version, translated.Version+1)
	}

	status, raw = apiRequest(t, app, http.MethodPost, path, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("repeat status = %d body %s, want 200", status, raw)
	}
	if again := decodeData[content.Entry](t, raw); again.Version != got.Version {
		t.Fatalf("repeat changed version %d to %d", got.Version, again.Version)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+uuid.NewString()+"/translation/up-to-date", editor, nil); status != http.StatusNotFound {
		t.Fatalf("unknown entry status = %d body %s, want 404", status, raw)
	}
}
