package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type searchResponse struct {
	Data []struct {
		Type        string     `json:"type"`
		Slug        string     `json:"slug"`
		Title       string     `json:"title"`
		Excerpt     string     `json:"excerpt"`
		Rank        float64    `json:"rank"`
		URL         string     `json:"url"`
		PublishedAt *time.Time `json:"published_at"`
	} `json:"data"`
}

// searchWord returns a made-up word no other test entry contains, so each test
// sees only its own rows in the shared database.
func searchWord() string {
	return "zq" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
}

func insertSearchEntry(t *testing.T, pool *pgxpool.Pool, lang, status, title, text, seo string) string {
	t.Helper()
	slug := "s-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	body, err := json.Marshal([]map[string]any{{
		"_type":    "block",
		"children": []map[string]any{{"_type": "span", "text": text}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if seo == "" {
		seo = `{}`
	}
	published := time.Now().Add(-time.Hour)
	if _, err := pool.Exec(context.Background(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at)
		VALUES ($1, 'post', $2, $3, $4, $5::text, $6, $7::jsonb, $8::jsonb, $9,
			CASE WHEN $5::text = 'scheduled' THEN now() + interval '1 day' END)`,
		uuid.New(), slug, lang, uuid.New(), status, title, string(body), seo, published); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return slug
}

func searchRequest(t *testing.T, lang, q string, extra string) string {
	t.Helper()
	return "/api/public/v1/search?lang=" + url.QueryEscape(lang) + "&q=" + url.QueryEscape(q) + extra
}

func TestPublicSearchRanksTitleAboveBody(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	bodySlug := insertSearchEntry(t, pool, lang, "published", "Unrelated heading", "the body mentions "+word+" once", "")
	titleSlug := insertSearchEntry(t, pool, lang, "published", "All about "+word, "nothing else here", "")

	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, word, ""), "", nil)
	if status != http.StatusOK {
		t.Fatalf("search = %d %s", status, raw)
	}
	var got searchResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if len(got.Data) != 2 || got.Data[0].Slug != titleSlug || got.Data[1].Slug != bodySlug {
		t.Fatalf("results = %s, want title match %s before body match %s", raw, titleSlug, bodySlug)
	}
	if got.Data[0].Rank <= got.Data[1].Rank {
		t.Fatalf("ranks = %v, %v; want title match higher", got.Data[0].Rank, got.Data[1].Rank)
	}
	hit := got.Data[1]
	if hit.Type != "post" || hit.Title != "Unrelated heading" || !strings.Contains(hit.Excerpt, word) ||
		!strings.HasPrefix(hit.URL, "http") || !strings.Contains(hit.URL, bodySlug) || hit.PublishedAt == nil {
		t.Fatalf("hit = %+v", hit)
	}
	if strings.Contains(hit.Excerpt, "<b>") {
		t.Fatalf("excerpt carries markup: %q", hit.Excerpt)
	}
}

func TestPublicSearchExcludesUnpublishedAndNoindex(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	visible := insertSearchEntry(t, pool, lang, "published", word, "", "")
	insertSearchEntry(t, pool, lang, "draft", word, "", "")
	insertSearchEntry(t, pool, lang, "scheduled", word, "", "")
	insertSearchEntry(t, pool, lang, "private", word, "", "")
	insertSearchEntry(t, pool, lang, "trash", word, "", "")
	insertSearchEntry(t, pool, lang, "published", word, "", `{"robots":"NoIndex, follow"}`)

	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, word, ""), "", nil)
	var got searchResponse
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("search = %d %s", status, raw)
	}
	if len(got.Data) != 1 || got.Data[0].Slug != visible {
		t.Fatalf("results = %s, want only %s", raw, visible)
	}
}

func TestPublicSearchIsolatesLanguages(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	other := publicAPILanguage(t, pool)
	word := searchWord()
	mine := insertSearchEntry(t, pool, lang, "published", word, "", "")
	insertSearchEntry(t, pool, other, "published", word, "", "")

	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, word, ""), "", nil)
	var got searchResponse
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("search = %d %s", status, raw)
	}
	if len(got.Data) != 1 || got.Data[0].Slug != mine {
		t.Fatalf("results = %s, want only %s", raw, mine)
	}
}

func TestPublicSearchStemsEnglish(t *testing.T) {
	app, pool := testApp(t)
	word := searchWord()
	slug := insertSearchEntry(t, pool, "en", "published", word+" notes", "she was running quickly", "")

	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, "en", word+" runs", ""), "", nil)
	var got searchResponse
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("search = %d %s", status, raw)
	}
	if len(got.Data) != 1 || got.Data[0].Slug != slug {
		t.Fatalf("english stemming: results = %s, want %s", raw, slug)
	}
}

func TestPublicSearchHebrewUsesSimpleConfig(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix, direction) VALUES ('he', 'he', 'rtl')
		ON CONFLICT (code) DO UPDATE SET active = true`); err != nil {
		t.Fatalf("insert hebrew: %v", err)
	}
	var cfg string
	if err := pool.QueryRow(ctx, `SELECT entry_search_config('he')::text`).Scan(&cfg); err != nil || cfg != "simple" {
		t.Fatalf("hebrew config = %q, %v; want simple", cfg, err)
	}
	word := searchWord()
	slug := insertSearchEntry(t, pool, "he", "published", "שלום "+word, "ירושלים היא עיר running", "")

	for _, q := range []string{"ירושלים " + word, "שלום " + word} {
		status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, "he", q, ""), "", nil)
		var got searchResponse
		if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("search %q = %d %s", q, status, raw)
		}
		if len(got.Data) != 1 || got.Data[0].Slug != slug {
			t.Fatalf("search %q = %s, want %s", q, raw, slug)
		}
	}
	// simple does not stem, so an English inflection does not match.
	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, "he", word+" runs", ""), "", nil)
	var got searchResponse
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil || len(got.Data) != 0 {
		t.Fatalf("simple config stemmed: %d %s", status, raw)
	}
}

func TestPublicSearchHostileInput(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	slug := insertSearchEntry(t, pool, lang, "published", word, "", "")

	for _, tc := range []struct {
		q    string
		want int
	}{
		{"'; DROP TABLE entries; --", http.StatusOK},
		{`"unterminated`, http.StatusOK},
		{"!!! & | <-> :* ( ) \\", http.StatusOK},
		{word + `') OR 1=1 --`, http.StatusOK},
		{"-" + word, http.StatusOK},
		{"a\x00b", http.StatusUnprocessableEntity},
		{"a\xffb", http.StatusUnprocessableEntity},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, tc.q, ""), "", nil)
		if status != tc.want {
			t.Fatalf("search %q = %d %s, want %d", tc.q, status, raw, tc.want)
		}
	}
	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, word, ""), "", nil)
	var got searchResponse
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil || len(got.Data) != 1 || got.Data[0].Slug != slug {
		t.Fatalf("search after hostile input = %d %s", status, raw)
	}
}

func TestPublicSearchValidation(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	if _, err := pool.Exec(context.Background(), `UPDATE languages SET active = false WHERE code = $1`, lang); err != nil {
		t.Fatal(err)
	}
	active := publicAPILanguage(t, pool)
	for _, tc := range []struct {
		name, path string
		want       int
	}{
		{"missing q", "/api/public/v1/search?lang=" + active, http.StatusUnprocessableEntity},
		{"blank q", searchRequest(t, active, "   ", ""), http.StatusUnprocessableEntity},
		{"long q", searchRequest(t, active, strings.Repeat("ש", publicSearchMaxQuery+1), ""), http.StatusUnprocessableEntity},
		{"max q", searchRequest(t, active, " "+strings.Repeat("ש", publicSearchMaxQuery)+" ", ""), http.StatusOK},
		{"missing lang", "/api/public/v1/search?q=hello", http.StatusUnprocessableEntity},
		{"inactive lang", searchRequest(t, lang, "hello", ""), http.StatusUnprocessableEntity},
		{"bad limit", searchRequest(t, active, "hello", "&limit=0"), http.StatusUnprocessableEntity},
	} {
		if status, raw := apiRequest(t, app, http.MethodGet, tc.path, "", nil); status != tc.want {
			t.Fatalf("%s: status = %d %s, want %d", tc.name, status, raw, tc.want)
		}
	}
}

func TestPublicSearchClampsLimit(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	for range 55 {
		insertSearchEntry(t, pool, lang, "published", word, "", "")
	}
	for _, tc := range []struct {
		extra string
		want  int
	}{{"", 20}, {"&limit=5", 5}, {"&limit=500", 50}} {
		status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, word, tc.extra), "", nil)
		var got searchResponse
		if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("search %q = %d %s", tc.extra, status, raw)
		}
		if len(got.Data) != tc.want {
			t.Fatalf("limit %q returned %d results, want %d", tc.extra, len(got.Data), tc.want)
		}
	}
}

// The front door lowercases search keys; that is only sound while case never
// changes what a search returns.
func TestPublicSearchIsShareableAndCaseInsensitive(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	slug := insertSearchEntry(t, pool, lang, "published", "All about "+word, "nothing else here", "")

	for _, q := range []string{word, strings.ToUpper(word)} {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, searchRequest(t, lang, q, ""), nil))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search %q = %d %s", q, resp.StatusCode, raw)
		}
		if control := strings.ToLower(resp.Header.Get("Cache-Control")); strings.Contains(control, "no-store") || strings.Contains(control, "private") {
			t.Fatalf("search Cache-Control = %q, want shareable", control)
		}
		var got searchResponse
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		if len(got.Data) != 1 || got.Data[0].Slug != slug {
			t.Fatalf("search %q = %s, want %s", q, raw, slug)
		}
	}
}

func TestPublicSearchRejectsMoreThanTwelveWords(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	twelve := strings.TrimSpace(strings.Repeat("word ", publicSearchMaxWords))
	if status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, twelve, ""), "", nil); status != http.StatusOK {
		t.Fatalf("12 words = %d %s, want 200", status, raw)
	}
	status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, twelve+" word", ""), "", nil)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"q"`) {
		t.Fatalf("13 words = %d %s, want 422 on field q", status, raw)
	}
}

// A lock wait counts toward statement_timeout, so holding the table stands in
// for a query that is slow on its own.
func TestPublicSearchTimeoutIsServiceUnavailable(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE entries IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, searchRequest(t, lang, "anything", ""), nil), fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("search under a held lock: %v, want the statement timeout to answer first", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("timed-out search = %d %v %s, want 503 with Retry-After", resp.StatusCode, resp.Header, raw)
	}
	if strings.Contains(strings.ToLower(string(raw)), "statement") || strings.Contains(string(raw), "57014") {
		t.Fatalf("timed-out search leaks database text: %s", raw)
	}
}
