package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func insertPublicAPITerm(t *testing.T, pool *pgxpool.Pool, lang, slug string, group uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, $3, $3, $4)`, id, lang, slug, group); err != nil {
		t.Fatalf("insert term %s: %v", slug, err)
	}
	return id
}

func TestPublicListsNameOnlyActiveLanguages(t *testing.T) {
	app, pool := testApp(t)
	lang, other, retired := publicAPILanguage(t, pool), publicAPILanguage(t, pool), publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	group := uuid.New()
	for _, code := range []string{lang, other, retired} {
		entry, _ := insertPublicAPIEntry(t, pool, code, "listed", "published", &published, nil, "", "")
		term := insertPublicAPITerm(t, pool, code, "listed", group)
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry, term); err != nil {
			t.Fatalf("link term: %v", err)
		}
	}
	get := func(path string) map[string]any {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1"+path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %s, want 200", path, status, raw)
		}
		return decodePublicAPIBody(t, raw)
	}
	check := func(when string, retiredListed bool) {
		t.Helper()
		counts := get("/entries?lang=" + lang)["counts"].(map[string]any)
		if counts[lang] != 1.0 || counts[other] != 1.0 {
			t.Errorf("%s: counts = %v, want 1 for %s and %s", when, counts, lang, other)
		}
		if _, listed := counts[retired]; listed != retiredListed {
			t.Errorf("%s: counts lists the third language = %t, want %t", when, listed, retiredListed)
		}
		translations := map[string]bool{}
		for _, item := range get("/terms/tag/" + lang + "/listed/entries")["translations"].([]any) {
			translations[item.(map[string]any)["lang"].(string)] = true
		}
		if !translations[other] || translations[retired] != retiredListed || translations[lang] {
			t.Errorf("%s: term translations = %v, want %s, and %s listed = %t", when, translations, other, retired, retiredListed)
		}
	}
	setActive := func(active bool) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = $2 WHERE code = $1`, retired, active); err != nil {
			t.Fatalf("switch language: %v", err)
		}
	}
	check("switched on", true)
	setActive(false)
	check("switched off", false)
	setActive(true)
	check("switched on again", true)
}

// A lock wait counts toward statement_timeout, so holding the table stands in
// for lists that are slow on their own.
func TestPublicListTimeoutIsServiceUnavailable(t *testing.T) {
	_, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	insertPublicAPITerm(t, pool, lang, "slow", uuid.New())
	cursor := encodeCursor(content.PublishedCursor{PublishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), ID: uuid.New()})
	type connections struct{ used, fresh *fiber.App }
	apps := map[string]connections{}
	for _, path := range []string{
		"/api/public/v1/entries?lang=" + lang,
		"/api/public/v1/entries?counts=false&lang=" + lang,
		"/api/public/v1/entries?lang=" + lang + "&cursor=" + cursor,
		"/api/public/v1/terms?lang=" + lang,
		"/api/public/v1/terms/tag/" + lang + "/slow/entries",
		"/api/public/v1/terms/tag/" + lang + "/slow/entries?cursor=" + cursor,
	} {
		// One connection each. The request before the lock prepares the queries on
		// the used one, so only the new one prepares them under the lock.
		open := func() *fiber.App { return appOn(testdb.OpenWithParam(t, pool, "pool_max_conns", "1")) }
		apps[path] = connections{used: open(), fresh: open()}
		if status, raw := apiRequest(t, apps[path].used, http.MethodGet, path, "", nil); status != http.StatusOK {
			t.Fatalf("GET %s = %d %s, want 200", path, status, raw)
		}
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE entries IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for path, open := range apps {
		for conn, app := range map[string]*fiber.App{"a used": open.used, "a new": open.fresh} {
			wg.Go(func() {
				resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), fiber.TestConfig{Timeout: 6 * time.Second})
				if err != nil {
					t.Errorf("GET %s on %s connection under a held lock: %v, want the time limit to answer first", path, conn, err)
					return
				}
				defer func() { _ = resp.Body.Close() }()
				raw, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
					t.Errorf("timed-out GET %s on %s connection = %d Retry-After %q %s, want 503 with Retry-After", path, conn, resp.StatusCode, resp.Header.Get("Retry-After"), raw)
				}
				if text := strings.ToLower(string(raw)); strings.Contains(text, "statement") || strings.Contains(text, "query") {
					t.Errorf("timed-out GET %s shows database text: %s", path, raw)
				}
			})
		}
	}
	wg.Wait()
}

func TestTermListCursorTimeoutIsServiceUnavailable(t *testing.T) {
	_, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	path := "/api/public/v1/terms?lang=" + lang + "&cursor=" + encodeTermCursor(terms.PublicCursor{Taxonomy: "tag", Name: "slow", ID: uuid.New()})
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE terms IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	resp, err := appOn(pool).Test(httptest.NewRequest(http.MethodGet, path, nil), fiber.TestConfig{Timeout: 6 * time.Second})
	if err != nil {
		t.Fatalf("GET %s under a held lock: %v, want the time limit to answer first", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Errorf("GET %s under a held lock = %d Retry-After %q %s, want 503 with Retry-After", path, resp.StatusCode, resp.Header.Get("Retry-After"), raw)
	}
}
