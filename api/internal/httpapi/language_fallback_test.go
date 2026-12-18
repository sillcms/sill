package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type fixedSettings settings.Public

func (f fixedSettings) Public(context.Context) (settings.Public, error) {
	return settings.Public(f), nil
}

func fallbackApp(pool *pgxpool.Pool, rules settings.LanguageFallback) *fiber.App {
	notifier := &testdb.Notifier{}
	return New(Deps{
		Pool:          pool,
		Store:         content.NewStore(pool, notifier),
		Redirects:     redirects.NewStore(pool, notifier),
		Menus:         menus.NewStore(pool, notifier),
		Terms:         terms.NewStore(pool, notifier),
		Media:         media.NewStore(pool, nil, notifier, nil),
		Auth:          auth.NewStore(pool),
		SiteURL:       "https://example.test",
		SettingsCache: fixedSettings{LanguageFallback: rules},
	})
}

func insertFallbackEntry(t *testing.T, pool *pgxpool.Pool, typ, lang, slug string, group uuid.UUID, publishedAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at)
		VALUES ($1, $2, $3, $4, $5, 'published', $3, '[]'::jsonb, '{}'::jsonb, $6)`,
		id, typ, slug, lang, group, publishedAt); err != nil {
		t.Fatalf("insert %s %s/%s: %v", typ, lang, slug, err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, id) })
	return id
}

func TestPublicAPILanguageFallback(t *testing.T) {
	_, pool := testApp(t)
	var def string
	if err := pool.QueryRow(context.Background(), `SELECT code FROM languages WHERE is_default`).Scan(&def); err != nil {
		t.Fatalf("default language: %v", err)
	}
	other := publicAPILanguage(t, pool)
	suffix := uuid.NewString()[:8]
	// Far in the future, so these lead the newest-first lists.
	at := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	untranslated := insertFallbackEntry(t, pool, "post", def, "only-default-"+suffix, uuid.New(), at)
	translatedGroup := uuid.New()
	original := insertFallbackEntry(t, pool, "post", def, "original-"+suffix, translatedGroup, at.Add(-time.Minute))
	translation := insertFallbackEntry(t, pool, "post", other, "translation-"+suffix, translatedGroup, at.Add(-2*time.Minute))
	insertFallbackEntry(t, pool, "page", def, "about-"+suffix, uuid.New(), at)

	type listed struct {
		Data   []content.Entry  `json:"data"`
		Counts map[string]int64 `json:"counts"`
	}
	list := func(app *fiber.App) listed {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?type=post&limit=100&lang="+other, "", nil)
		if status != fiber.StatusOK {
			t.Fatalf("list status = %d body %s", status, raw)
		}
		var out listed
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		return out
	}
	ids := func(entries []content.Entry) map[uuid.UUID]bool {
		out := map[uuid.UUID]bool{}
		for _, e := range entries {
			out[e.ID] = true
		}
		return out
	}
	detail := func(app *fiber.App, typ, slug string) (int, map[string]any) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/"+typ+"/"+other+"/"+slug, "", nil)
		if status != fiber.StatusOK {
			return status, nil
		}
		return status, decodePublicAPIBody(t, raw)["data"].(map[string]any)
	}

	hide := fallbackApp(pool, settings.LanguageFallback{Post: settings.FallbackHide, Page: settings.FallbackHide})
	if status, _ := detail(hide, "post", "only-default-"+suffix); status != fiber.StatusNotFound {
		t.Fatalf("hide: untranslated post status = %d, want 404", status)
	}
	if got := ids(list(hide).Data); got[untranslated] || got[original] || !got[translation] {
		t.Fatalf("hide: list = %v, want only the translation", got)
	}

	fallback := fallbackApp(pool, settings.LanguageFallback{Post: settings.FallbackDefault, Page: settings.FallbackHide})
	status, entry := detail(fallback, "post", "only-default-"+suffix)
	if status != fiber.StatusOK || entry["id"] != untranslated.String() || entry["lang"] != def {
		t.Fatalf("default: untranslated post = %d %v, want the %s version", status, entry, def)
	}
	if entry["url"] != "https://example.test/blog/only-default-"+suffix+"/" {
		t.Fatalf("default: url = %v, want the default language's address", entry["url"])
	}
	if status, _ := detail(fallback, "post", "original-"+suffix); status != fiber.StatusNotFound {
		t.Fatalf("default: post translated under another slug status = %d, want 404", status)
	}
	if status, entry := detail(fallback, "post", "translation-"+suffix); status != fiber.StatusOK || entry["id"] != translation.String() {
		t.Fatalf("default: translation = %d %v, want the translation", status, entry)
	}
	if status, _ := detail(fallback, "page", "about-"+suffix); status != fiber.StatusNotFound {
		t.Fatalf("default for posts only: untranslated page status = %d, want 404", status)
	}
	page := list(fallback)
	if got := ids(page.Data); !got[untranslated] || got[original] || !got[translation] {
		t.Fatalf("default: list = %v, want the untranslated post and the translation", got)
	}
	// Every default-language post shows in the other language once: as itself
	// or as its translation.
	if page.Counts[other] != page.Counts[def] {
		t.Fatalf("default: counts = %v, want %s to match %s", page.Counts, other, def)
	}

	pages := fallbackApp(pool, settings.LanguageFallback{Post: settings.FallbackHide, Page: settings.FallbackDefault})
	if status, _ := detail(pages, "page", "about-"+suffix); status != fiber.StatusOK {
		t.Fatalf("default for pages: untranslated page status = %d, want 200", status)
	}
	if status, _ := detail(pages, "post", "only-default-"+suffix); status != fiber.StatusNotFound {
		t.Fatalf("default for pages only: untranslated post status = %d, want 404", status)
	}
}

func TestPublicAPILanguageFallbackAddsNoQuery(t *testing.T) {
	_, pool := testApp(t)
	var def string
	if err := pool.QueryRow(context.Background(), `SELECT code FROM languages WHERE is_default`).Scan(&def); err != nil {
		t.Fatalf("default language: %v", err)
	}
	other := publicAPILanguage(t, pool)
	slug := "counted-fallback-" + uuid.NewString()[:8]
	insertFallbackEntry(t, pool, "page", def, slug, uuid.New(), time.Now())

	cfg, err := pgxpool.ParseConfig(pool.Config().ConnString())
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	counter := &queryCounter{}
	cfg.ConnConfig.Tracer = counter
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)
	app := fallbackApp(traced, settings.LanguageFallback{Post: settings.FallbackHide, Page: settings.FallbackDefault})

	// Languages, the entry with its terms, and its translations, as without a fallback.
	counter.n.Store(0)
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/page/"+other+"/"+slug, "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	if got := counter.n.Load(); got != 3 {
		t.Fatalf("queries = %d, want 3", got)
	}
}
