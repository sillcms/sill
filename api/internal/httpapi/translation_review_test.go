package httpapi

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func userToken(t *testing.T, pool *pgxpool.Pool, role string) (uuid.UUID, string) {
	t.Helper()
	id := testdb.User(t, pool, role)
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), id, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return id, token
}

func createTranslatedPair(t *testing.T, app *fiber.App, pool *pgxpool.Pool, token, tok string) (content.Entry, content.Entry) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "post", "slug": "pair-source-" + tok, "lang": "en", "title": "Source"})
	if status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}
	source := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "post", "slug": "pair-de-" + tok, "lang": "de", "title": "Quelle",
			"translation_group": source.TranslationGroup.String(), "translation_status": "done"})
	if status != http.StatusCreated {
		t.Fatalf("create translation: %d %s", status, raw)
	}
	return source, decodeData[content.Entry](t, raw)
}

func deState(t *testing.T, app *fiber.App, token string, id uuid.UUID) translationProgressResponse {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+id.String()+"/translations", token, nil)
	if status != http.StatusOK {
		t.Fatalf("translations status = %d body %s", status, raw)
	}
	for _, item := range decodeData[[]translationProgressResponse](t, raw) {
		if item.Lang == "de" {
			return item
		}
	}
	t.Fatalf("no de state: %s", raw)
	return translationProgressResponse{}
}

func publishEntry(t *testing.T, app *fiber.App, token string, id uuid.UUID) {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token, map[string]any{"status": "published"})
	if status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
}

func TestSourceChangedByRecordsTheFlaggingChange(t *testing.T) {
	app, pool := testApp(t)
	aliceID, alice := userToken(t, pool, "editor")
	_, bob := userToken(t, pool, "editor")
	tok := uuid.NewString()[:8]
	source, translated := createTranslatedPair(t, app, pool, alice, tok)

	status, raw := putEntry(t, app, pool, source.ID, alice,
		map[string]any{"type": "post", "slug": "pair-source-" + tok, "lang": "en", "title": "Source", "excerpt": "New summary"})
	if status != http.StatusOK {
		t.Fatalf("excerpt edit: %d %s", status, raw)
	}
	de := deState(t, app, alice, translated.ID)
	if de.SourceChanged == nil || !*de.SourceChanged {
		t.Fatalf("excerpt edit did not flag the translation: %+v", de)
	}
	if de.SourceChangedBy == nil || de.SourceChangedBy.ID != aliceID || de.SourceChangedAt == nil {
		t.Fatalf("source_changed_by/at = %+v/%v, want %s and a time", de.SourceChangedBy, de.SourceChangedAt, aliceID)
	}
	flaggedAt := *de.SourceChangedAt

	publishEntry(t, app, alice, source.ID)
	status, raw = putEntry(t, app, pool, source.ID, bob,
		map[string]any{"type": "post", "slug": "pair-source-" + tok, "lang": "en", "title": "Unpublished rewrite", "excerpt": "New summary"})
	if status != http.StatusOK {
		t.Fatalf("draft edit: %d %s", status, raw)
	}
	de = deState(t, app, alice, translated.ID)
	if de.SourceChangedBy == nil || de.SourceChangedBy.ID != aliceID || de.SourceChangedAt == nil || !de.SourceChangedAt.Equal(flaggedAt) {
		t.Fatalf("after a draft-only edit source_changed_by/at = %+v/%v, want %s at %v", de.SourceChangedBy, de.SourceChangedAt, aliceID, flaggedAt)
	}
}

func TestTranslationStateIncludesWorkingDraft(t *testing.T) {
	app, pool := testApp(t)
	aliceID, alice := userToken(t, pool, "editor")
	bobID, bob := userToken(t, pool, "editor")
	tok := uuid.NewString()[:8]
	_, translated := createTranslatedPair(t, app, pool, alice, tok)
	publishEntry(t, app, alice, translated.ID)
	live := deState(t, app, alice, translated.ID)
	if live.Translator == nil || live.Translator.ID != aliceID || live.UpdatedAt == nil {
		t.Fatalf("live translator/updated_at = %+v/%v, want %s", live.Translator, live.UpdatedAt, aliceID)
	}

	var version int
	if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, translated.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	resp := putWithVersion(t, app, "/api/v1/admin/entries/"+translated.ID.String()+"?autosave=1", bob, strconv.Quote(strconv.Itoa(version)),
		map[string]any{"type": "post", "slug": "pair-de-" + tok, "lang": "de", "title": "Quelle korrigiert"})
	if resp.status != http.StatusOK {
		t.Fatalf("draft autosave: %d %s", resp.status, resp.body)
	}
	de := deState(t, app, alice, translated.ID)
	if de.Title != "Quelle korrigiert" || de.Status != "published" {
		t.Fatalf("title/status = %q/%q, want the draft title on a published entry", de.Title, de.Status)
	}
	if de.Translator == nil || de.Translator.ID != bobID {
		t.Fatalf("translator = %+v, want draft editor %s", de.Translator, bobID)
	}
	if de.UpdatedAt == nil || !de.UpdatedAt.After(*live.UpdatedAt) {
		t.Fatalf("updated_at = %v, want after the live edit %v", de.UpdatedAt, live.UpdatedAt)
	}
}

func TestMarkTranslationUpToDateRefusesSourceEntries(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	tok := uuid.NewString()[:8]
	source, translated := createTranslatedPair(t, app, pool, editor, tok)

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+source.ID.String()+"/translation/up-to-date", editor, nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("source entry status = %d body %s, want 422", status, raw)
	}

	status, raw = putEntry(t, app, pool, source.ID, editor,
		map[string]any{"type": "post", "slug": "pair-source-" + tok, "lang": "en", "title": "Source changed"})
	if status != http.StatusOK {
		t.Fatalf("edit source: %d %s", status, raw)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM entries WHERE id = $1`, source.ID); err != nil {
		t.Fatalf("delete source: %v", err)
	}
	status, raw = putEntry(t, app, pool, translated.ID, editor,
		map[string]any{"type": "post", "slug": "pair-de-" + tok, "lang": "en", "title": "Quelle"})
	if status != http.StatusOK {
		t.Fatalf("move translation to the default language: %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+translated.ID.String()+"/translation/up-to-date", editor, nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("moved entry status = %d body %s, want 422", status, raw)
	}
	var flagged bool
	if err := pool.QueryRow(t.Context(), `SELECT source_changed FROM entries WHERE id = $1`, translated.ID).Scan(&flagged); err != nil {
		t.Fatal(err)
	}
	if !flagged {
		t.Fatal("a refused request cleared source_changed")
	}
}
