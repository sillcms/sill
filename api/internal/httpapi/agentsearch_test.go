package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"

	"gocms/api/internal/sitecache"
)

// TestAgentSearchThroughFrontDoorIsPublishedOnly runs /.well-known/search
// through the front door to this API and the database: a draft, scheduled,
// private or trashed entry never shows up, by title or otherwise.
func TestAgentSearchThroughFrontDoorIsPublishedOnly(t *testing.T) {
	app, pool := testApp(t)
	api := httptest.NewServer(adaptor.FiberApp(app))
	t.Cleanup(api.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:    "http://renderer.invalid",
		APIOrigin: api.URL,
		Cache:     sitecache.NewMemoryStore(1 << 20),
		Timeout:   5 * time.Second,
		SiteBehavior: func(context.Context) (sitecache.SiteBehavior, error) {
			return sitecache.SiteBehavior{SearchForAgents: true}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	lang := publicAPILanguage(t, pool)
	word, draftWord := searchWord(), searchWord()
	visible := insertSearchEntry(t, pool, lang, "published", word, "", "")
	for _, status := range []string{"draft", "scheduled", "private", "trash"} {
		insertSearchEntry(t, pool, lang, status, word+" "+draftWord, "", "")
	}
	// The same word in a second active language must not leak into this one.
	otherLang := publicAPILanguage(t, pool)
	otherSlug := insertSearchEntry(t, pool, otherLang, "published", word, "", "")

	search := func(lang, q string) searchResponse {
		t.Helper()
		resp, err := door.Test(httptest.NewRequest(http.MethodGet, "/.well-known/search?lang="+lang+"&q="+q, nil), fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("search %s: %v", q, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		var got searchResponse
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("search %s = %d %s, want 200 JSON", q, resp.StatusCode, raw)
		}
		return got
	}

	if got := search(lang, word); len(got.Data) != 1 || got.Data[0].Slug != visible {
		t.Fatalf("results = %+v, want only the published %s", got.Data, visible)
	}
	if got := search(otherLang, word); len(got.Data) != 1 || got.Data[0].Slug != otherSlug {
		t.Fatalf("%s results = %+v, want only its own entry %s", otherLang, got.Data, otherSlug)
	}
	if got := search(lang, draftWord); len(got.Data) != 0 {
		t.Fatalf("unpublished titles found: %+v", got.Data)
	}
}
