package httpapi

import (
	"context"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPublicAPIUnicodeSlug(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	insertPublicAPIEntry(t, pool, lang, "معلومات-الزوار", "published", &published, nil, "", "")
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES (gen_random_uuid(), 'tag', $1, 'שלום', 'Shalom', gen_random_uuid())`, lang); err != nil {
		t.Fatal(err)
	}

	// The canonical encoded spelling, and another spelling that canonicalises
	// to the same slug, read the same entry.
	for name, spelling := range map[string]string{
		"encoded":   "%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1",
		"raw UTF-8": "معلومات-الزوار",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/"+spelling, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s: status = %d, body %s", name, status, raw)
		}
		entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
		if entry["slug"] != "معلومات-الزوار" {
			t.Errorf("%s: slug = %v", name, entry["slug"])
		}
		want := "https://example.test/" + lang + "/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/"
		if entry["url"] != want {
			t.Errorf("%s: url = %v, want %s", name, entry["url"], want)
		}
	}

	// Uppercase Cyrillic canonicalises to the stored lowercase spelling.
	insertPublicAPIEntry(t, pool, lang, "привет", "published", &published, nil, "", "")
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/%D0%9F%D1%80%D0%B8%D0%B2%D0%B5%D1%82", "", nil)
	if status != http.StatusOK {
		t.Fatalf("uppercase Cyrillic: status = %d, body %s", status, raw)
	}
	if got := decodePublicAPIBody(t, raw)["data"].(map[string]any)["slug"]; got != "привет" {
		t.Errorf("uppercase Cyrillic: slug = %v", got)
	}

	// A term archive reads the same way.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/tag/"+lang+"/%D7%A9%D7%9C%D7%95%D7%9D", "", nil)
	if status != http.StatusOK {
		t.Fatalf("term: status = %d, body %s", status, raw)
	}
}

type publicAPIQueryCounter struct {
	queries atomic.Int64
}

func (c *publicAPIQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.queries.Add(1)
	return ctx
}

func (c *publicAPIQueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPublicAPIInvalidSlugDoesNotQuery(t *testing.T) {
	// Migrate through the usual test pool, then watch every query the app pool
	// makes. An invalid UTF-8 slug is refused before even the language read.
	_, pool := testApp(t)
	_ = pool
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	counter := &publicAPIQueryCounter{}
	cfg.ConnConfig.Tracer = counter
	traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)
	app := appOn(traced)

	for _, route := range []string{
		"/api/public/v1/entries/post/en/%FF",
		"/api/public/v1/terms/tag/en/%FF",
		"/api/public/v1/terms/tag/en/%FF/entries",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, route, "", nil)
		if status != http.StatusNotFound {
			t.Fatalf("%s: status = %d, body %s; want 404", route, status, raw)
		}
	}
	if got := counter.queries.Load(); got != 0 {
		t.Fatalf("invalid slugs ran %d database queries, want none", got)
	}
}
