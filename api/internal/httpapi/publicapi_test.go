package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

func publicAPILanguage(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	code := "x" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if _, err := pool.Exec(context.Background(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $1, false)`, code); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	return code
}

func insertPublicAPIEntry(t *testing.T, pool *pgxpool.Pool, lang, slug, status string, publishedAt, publishAt *time.Time, body, seo string) (uuid.UUID, uuid.UUID) {
	t.Helper()
	id, group := uuid.New(), uuid.New()
	if body == "" {
		body = `[]`
	}
	if seo == "" {
		seo = `{}`
	}
	_, err := pool.Exec(context.Background(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at)
		VALUES ($1, 'post', $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9, $10)`,
		id, slug, lang, group, status, "Title "+slug, body, seo, publishedAt, publishAt)
	if err != nil {
		t.Fatalf("insert entry %s: %v", slug, err)
	}
	return id, group
}

func decodePublicAPIBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode response %s: %v", raw, err)
	}
	return out
}

func TestPublicAPIEntryDetailShape(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	otherLang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/pic.jpg","alt":"pic","width":1200,"height":800}]`
	seo := `{"title":"SEO","og_image":"/media/og.jpg"}`
	id, group := insertPublicAPIEntry(t, pool, lang, "detail-entry", "published", &published, nil, body, seo)
	insertPublicAPIEntry(t, pool, otherLang, "detail-entry", "published", &published, nil, "", "")
	var translatedGroup uuid.UUID
	if err := pool.QueryRow(context.Background(), `SELECT translation_group FROM entries WHERE lang = $1 AND slug = 'detail-entry'`, otherLang).Scan(&translatedGroup); err != nil {
		t.Fatalf("read translation group: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE entries SET translation_group = $1 WHERE lang = $2 AND slug = 'detail-entry'`, group, otherLang); err != nil {
		t.Fatalf("join translation group: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE entries SET comments_closed = true WHERE id = $1`, id); err != nil {
		t.Fatalf("close comments: %v", err)
	}
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'category', $2, 'news', 'News', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
		t.Fatalf("link term: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/detail-entry", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	payload := decodePublicAPIBody(t, raw)
	entry, ok := payload["data"].(map[string]any)
	if !ok {
		t.Fatalf("entry data = %v", payload["data"])
	}
	allowed := []string{"body", "comments_closed", "cover", "excerpt", "fields", "id", "lang", "published_at", "seo", "slug", "terms", "title", "translation_group", "translations", "type", "updated_at", "url"}
	keys := make([]string, 0, len(entry))
	for key := range entry {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if fmt.Sprint(keys) != fmt.Sprint(allowed) {
		t.Fatalf("entry keys = %v, want %v", keys, allowed)
	}
	if entry["comments_closed"] != true {
		t.Fatalf("comments_closed = %v, want true", entry["comments_closed"])
	}
	if entry["url"] != "https://example.test/"+lang+"/blog/detail-entry/" {
		t.Fatalf("url = %v", entry["url"])
	}
	bodyJSON, err := json.Marshal(entry["body"])
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	if !strings.Contains(string(bodyJSON), `"src":"https://example.test/media/pic.jpg"`) {
		t.Fatalf("body image was not made absolute: %v", entry["body"])
	}
	if entry["seo"].(map[string]any)["og_image"] != "https://example.test/media/og.jpg" {
		t.Fatalf("seo og_image = %v", entry["seo"])
	}
	translations := entry["translations"].([]any)
	if len(translations) != 1 {
		t.Fatalf("translations = %v", translations)
	}
	translation := translations[0].(map[string]any)
	if translation["lang"] != otherLang || translation["url"] != "https://example.test/"+otherLang+"/blog/detail-entry/" {
		t.Fatalf("translation = %v", translation)
	}
	termsOut := entry["terms"].([]any)
	if len(termsOut) != 1 || termsOut[0].(map[string]any)["slug"] != "news" || termsOut[0].(map[string]any)["taxonomy"] != "category" {
		t.Fatalf("terms = %v", termsOut)
	}
	for _, forbidden := range []string{"author_id", "status", "publish_at", "created_at"} {
		if _, ok := entry[forbidden]; ok {
			t.Fatalf("internal field %s leaked", forbidden)
		}
	}
}

func TestPublicAPICommentsAnswerHasNoEmailOrState(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entryID, _ := insertPublicAPIEntry(t, pool, lang, "commented-entry", "published", &published, nil, "", "")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	root := uuid.New()
	reply := uuid.New()
	pending := uuid.New()
	hiddenReply := uuid.New()
	for _, row := range []struct {
		id      uuid.UUID
		parent  *uuid.UUID
		name    string
		email   string
		body    string
		state   string
		created time.Time
	}{
		{root, nil, "Root visitor", "Person@Example.com", "first\n<text>body</text>", "approved", published.Add(time.Minute)},
		{reply, &root, "Reply visitor", "reply@example.com", "reply body", "approved", published.Add(2 * time.Minute)},
		{pending, nil, "Pending visitor", "pending@example.com", "pending body", "pending", published.Add(3 * time.Minute)},
		{hiddenReply, &pending, "Hidden visitor", "hidden@example.com", "hidden body", "approved", published.Add(4 * time.Minute)},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, email, body, state, created_at)
			VALUES ($1, $2, $3, $4, lower($5), $6, $7, $8)`, row.id, entryID, row.parent, row.name, row.email, row.body, row.state, row.created); err != nil {
			t.Fatalf("insert comment %s: %v", row.id, err)
		}
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/comments/"+entryID.String(), "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	payload := decodePublicAPIBody(t, raw)
	data, ok := payload["data"].([]any)
	if !ok || len(data) != 2 {
		t.Fatalf("data = %v, want the approved root and reply", payload["data"])
	}
	first := data[0].(map[string]any)
	second := data[1].(map[string]any)
	if first["id"] != root.String() || second["id"] != reply.String() || second["parent_id"] != root.String() {
		t.Fatalf("comments = %v", data)
	}
	if _, present := first["parent_id"]; present {
		t.Fatalf("root parent_id present in %v", first)
	}
	if payload["more"] != false {
		t.Fatalf("more = %v, want false", payload["more"])
	}
	text := string(raw)
	for _, leaked := range []string{"person@example.com", "reply@example.com", "pending@example.com", "hidden@example.com", "email", "state", "pending body", "hidden body"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("public answer leaks %q: %s", leaked, text)
		}
	}
}

// publicAPIQueryCount counts the statements one pool sends.
type publicAPIQueryCount struct{ atomic.Int64 }

func (q *publicAPIQueryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.Add(1)
	return ctx
}

func (q *publicAPIQueryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestSecondPublicCommentsReadRunsNoDatabaseQuery(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config().Copy()
	var queries publicAPIQueryCount
	cfg.ConnConfig.Tracer = &queries
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	api := httptest.NewServer(adaptor.FiberApp(appOn(pool)))
	t.Cleanup(api.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:    "http://renderer.invalid",
		APIOrigin: api.URL,
		Cache:     sitecache.NewMemoryStore(1 << 20),
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	lang := publicAPILanguage(t, seed)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entryID, _ := insertPublicAPIEntry(t, seed, lang, "cached-comments", "published", &published, nil, "", "")
	if _, err := seed.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, email, body, state)
		VALUES ($1, $2, 'A reader', 'reader@example.com', 'Visible once cached', 'approved')`, uuid.New(), entryID); err != nil {
		t.Fatal(err)
	}
	path := "/api/public/v1/comments/" + entryID.String()
	get := func() int {
		t.Helper()
		resp, err := door.Test(httptest.NewRequest(http.MethodGet, path, nil), fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	if status := get(); status != http.StatusOK {
		t.Fatalf("first status = %d, want 200", status)
	}
	queries.Store(0)
	if status := get(); status != http.StatusOK {
		t.Fatalf("second status = %d, want 200", status)
	}
	if n := queries.Load(); n != 0 {
		t.Fatalf("second comments read ran %d database queries, want 0", n)
	}
}

func TestPublicAPICommentsAreNotFoundForAnUnpublishedEntry(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, statusValue := range []string{"draft", "trash"} {
		entryID, _ := insertPublicAPIEntry(t, pool, lang, statusValue+"-commented", statusValue, &published, nil, "", "")
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/comments/"+entryID.String(), "", nil)
		if status != http.StatusNotFound {
			t.Fatalf("%s entry status = %d, body %s; want 404", statusValue, status, raw)
		}
	}
}

func TestPublicAPICommentsOfAnUndeclaredTypeAreNotFound(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entryID, _ := insertPublicAPIEntry(t, pool, lang, "removed-type", "published", &published, nil, "", "")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET type = 'removed' WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/comments/"+entryID.String(), "", nil); status != http.StatusNotFound {
		t.Fatalf("status = %d, body %s; want 404", status, raw)
	}
}

// Every spelling that answers is a copy of its own in the page cache.
func TestPublicAPICommentsAnswerOneSpellingOfTheID(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	inserted, _ := insertPublicAPIEntry(t, pool, lang, "one-spelling", "published", &published, nil, "", "")
	const id = "abcdef00-0000-4000-8000-000000000001"
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET id = $2 WHERE id = $1`, inserted, id); err != nil {
		t.Fatal(err)
	}
	for spelling, want := range map[string]int{
		id:                              http.StatusOK,
		strings.ToUpper(id):             http.StatusNotFound,
		strings.ReplaceAll(id, "-", ""): http.StatusNotFound,
		"urn:uuid:" + id:                http.StatusNotFound,
	} {
		if status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/comments/"+spelling, "", nil); status != want {
			t.Errorf("%s: status = %d, body %s; want %d", spelling, status, raw, want)
		}
	}
}

func TestPublicAPIEntriesPaginateAndFilter(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for i := range 120 {
		published := base.Add(time.Duration(120-i) * time.Second)
		insertPublicAPIEntry(t, pool, lang, fmt.Sprintf("page-%03d", i), "published", &published, nil, "", "")
	}
	newest := base.Add(24 * time.Hour)
	insertPublicAPIEntry(t, pool, lang, "draft-hidden", "draft", &newest, nil, "", "")
	insertPublicAPIEntry(t, pool, lang, "scheduled-hidden", "scheduled", &newest, &newest, "", "")

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?lang="+lang+"&type=post&limit=200", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	first := decodePublicAPIBody(t, raw)
	data := first["data"].([]any)
	if len(data) != 100 {
		t.Fatalf("first page len = %d, want 100", len(data))
	}
	cursor, _ := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatalf("missing next_cursor in %v", first)
	}
	seen := map[string]bool{}
	previous := time.Now().Add(365 * 24 * time.Hour)
	for _, item := range data {
		entry := item.(map[string]any)
		if slug := entry["slug"].(string); slug == "draft-hidden" || slug == "scheduled-hidden" || seen[slug] {
			t.Fatalf("unexpected or duplicate slug %s", slug)
		} else {
			seen[slug] = true
		}
		publishedAt, err := time.Parse(time.RFC3339, entry["published_at"].(string))
		if err != nil {
			t.Fatalf("published_at: %v", err)
		}
		if publishedAt.After(previous) {
			t.Fatalf("entries are not newest-first")
		}
		previous = publishedAt
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?lang="+lang+"&type=post&limit=200&cursor="+cursor, "", nil)
	if status != http.StatusOK {
		t.Fatalf("second page status = %d, body %s", status, raw)
	}
	second := decodePublicAPIBody(t, raw)
	data = second["data"].([]any)
	if len(data) != 20 {
		t.Fatalf("second page len = %d, want 20", len(data))
	}
	if second["next_cursor"] != nil {
		t.Fatalf("second next_cursor = %v", second["next_cursor"])
	}
	for _, item := range data {
		slug := item.(map[string]any)["slug"].(string)
		if seen[slug] {
			t.Fatalf("duplicate slug across pages: %s", slug)
		}
	}
}

func TestPublicAPITermEntriesPaginate(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'archive', 'Archive', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for i := range 120 {
		published := base.Add(time.Duration(120-i) * time.Second)
		id, _ := insertPublicAPIEntry(t, pool, lang, fmt.Sprintf("archive-%03d", i), "published", &published, nil, "", "")
		if _, err := pool.Exec(context.Background(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
			t.Fatalf("link term: %v", err)
		}
	}

	path := "/api/public/v1/terms/tag/" + lang + "/archive/entries?limit=100"
	status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
	if status != http.StatusOK {
		t.Fatalf("first page status = %d, body %s", status, raw)
	}
	first := decodePublicAPIBody(t, raw)
	if got := len(first["data"].([]any)); got != 100 {
		t.Fatalf("first page len = %d, want 100", got)
	}
	cursor, _ := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatalf("missing next_cursor in %v", first)
	}
	status, raw = apiRequest(t, app, http.MethodGet, path+"&cursor="+cursor, "", nil)
	if status != http.StatusOK {
		t.Fatalf("second page status = %d, body %s", status, raw)
	}
	second := decodePublicAPIBody(t, raw)
	if got := len(second["data"].([]any)); got != 20 {
		t.Fatalf("second page len = %d, want 20", got)
	}
	if second["next_cursor"] != nil {
		t.Fatalf("second next_cursor = %v", second["next_cursor"])
	}
}

func TestPublicAPITermsPaginateWithCursor(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	for i := range 120 {
		if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
			VALUES ($1, 'tag', $2, $3, $4, $5)`, uuid.New(), lang, fmt.Sprintf("term-%03d", i), fmt.Sprintf("Term %03d", i), uuid.New()); err != nil {
			t.Fatalf("insert term: %v", err)
		}
	}

	path := "/api/public/v1/terms?lang=" + lang + "&taxonomy=tag&limit=100"
	status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
	if status != http.StatusOK {
		t.Fatalf("first page status = %d, body %s", status, raw)
	}
	first := decodePublicAPIBody(t, raw)
	if got := len(first["data"].([]any)); got != 100 {
		t.Fatalf("first page len = %d, want 100", got)
	}
	cursor, _ := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatalf("missing next_cursor in %v", first)
	}
	seen := map[string]bool{}
	for _, item := range first["data"].([]any) {
		seen[item.(map[string]any)["slug"].(string)] = true
	}

	status, raw = apiRequest(t, app, http.MethodGet, path+"&cursor="+cursor, "", nil)
	if status != http.StatusOK {
		t.Fatalf("second page status = %d, body %s", status, raw)
	}
	second := decodePublicAPIBody(t, raw)
	data := second["data"].([]any)
	if got := len(data); got != 20 {
		t.Fatalf("second page len = %d, want 20", got)
	}
	if second["next_cursor"] != nil {
		t.Fatalf("second next_cursor = %v", second["next_cursor"])
	}
	for _, item := range data {
		slug := item.(map[string]any)["slug"].(string)
		if seen[slug] {
			t.Fatalf("duplicate term across pages: %s", slug)
		}
	}
}

func TestPublicAPIRequiresKnownLanguage(t *testing.T) {
	app, _ := testApp(t)
	for _, path := range []string{
		"/api/public/v1/entries",
		"/api/public/v1/entries?lang=missing-language",
		"/api/public/v1/terms",
		"/api/public/v1/terms?lang=missing-language",
		"/api/public/v1/entries?lang=en&cursor=not-a-cursor",
		"/api/public/v1/terms?lang=en&cursor=not-a-cursor",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("GET %s status = %d, want 422, body %s", path, status, raw)
		}
	}
}

func TestPublicAPITermsRejectsOffset(t *testing.T) {
	app, _ := testApp(t)
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/terms?lang=en&offset=50", "", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("terms with offset status = %d body %s, want 400", status, raw)
	}
	if !strings.Contains(string(raw), "offset") {
		t.Fatalf("terms with offset response = %s, want the problem to name offset", raw)
	}
}

func TestPublicAPIHeadHasNoBody(t *testing.T) {
	app, _ := testApp(t)
	status, raw := apiRequest(t, app, http.MethodHead, "/api/public/v1/languages", "", nil)
	if status != http.StatusOK {
		t.Fatalf("HEAD status = %d, body %s", status, raw)
	}
	if len(raw) != 0 {
		t.Fatalf("HEAD body = %q, want empty", raw)
	}
}

func TestPublicAPITermsMenuLanguagesAndDiscovery(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'go', 'Go', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	menuID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO menus (id, location, lang, name) VALUES ($1, 'main', $2, 'Main')`, menuID, lang); err != nil {
		t.Fatalf("insert menu: %v", err)
	}

	type wantShape struct {
		keys   []string
		inData bool
	}
	for path, want := range map[string]wantShape{
		"/api/public/v1/languages":                         {keys: []string{"data"}},
		"/api/public/v1/entries?lang=" + lang:              {keys: []string{"data", "next_cursor", "counts"}},
		"/api/public/v1/terms?lang=" + lang:                {keys: []string{"data", "next_cursor"}},
		"/api/public/v1/terms/tag/" + lang + "/go":         {keys: []string{"id", "taxonomy", "lang", "slug", "name", "description"}, inData: true},
		"/api/public/v1/menus/main/" + lang:                {keys: []string{"location", "lang", "items"}, inData: true},
		"/api/public/v1/terms/tag/" + lang + "/go/entries": {keys: []string{"data", "next_cursor", "term", "translations"}},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d, body %s", path, status, raw)
		}
		out := decodePublicAPIBody(t, raw)
		subject := out
		if want.inData {
			data, ok := out["data"].(map[string]any)
			if !ok {
				t.Fatalf("GET %s data = %v", path, out["data"])
			}
			subject = data
		}
		for _, key := range want.keys {
			if _, ok := subject[key]; !ok {
				t.Fatalf("GET %s lacks key %s in %v", path, key, subject)
			}
		}
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/openapi.json", "", nil)
	if status != http.StatusOK || !json.Valid(raw) {
		t.Fatalf("openapi status = %d valid = %v", status, json.Valid(raw))
	}
	document := decodePublicAPIBody(t, raw)
	if document["openapi"] != "3.1.0" {
		t.Fatalf("openapi version = %v", document["openapi"])
	}
	paths, ok := document["paths"].(map[string]any)
	if !ok {
		t.Fatalf("openapi paths = %v", document["paths"])
	}
	gotPaths := make([]string, 0, len(paths))
	for path := range paths {
		gotPaths = append(gotPaths, path)
	}
	sort.Strings(gotPaths)
	wantPaths := []string{
		"/comments/{entry}", "/content-model", "/entries", "/entries/{type}/{lang}/{slug}", "/globals/{lang}", "/languages", "/menus/{location}/{lang}", "/openapi.json", "/search", "/settings",
		"/terms", "/terms/{taxonomy}/{lang}/{slug}", "/terms/{taxonomy}/{lang}/{slug}/entries",
	}
	if fmt.Sprint(gotPaths) != fmt.Sprint(wantPaths) {
		t.Fatalf("openapi paths = %v, want %v", gotPaths, wantPaths)
	}
}

func TestPublicAPIHidesInactiveLanguage(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id, _ := insertPublicAPIEntry(t, pool, lang, "retired-entry", "published", &published, nil, "", "")
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'retired', 'Retired', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
		t.Fatalf("link term: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO menus (id, location, lang, name) VALUES ($1, 'main', $2, 'Main')`, uuid.New(), lang); err != nil {
		t.Fatalf("insert menu: %v", err)
	}
	paths := []string{
		"/api/public/v1/entries/post/" + lang + "/retired-entry",
		"/api/public/v1/terms/tag/" + lang + "/retired/entries",
		"/api/public/v1/terms/tag/" + lang + "/retired",
		"/api/public/v1/menus/main/" + lang,
	}
	for _, path := range paths {
		if status, raw := apiRequest(t, app, http.MethodGet, path, "", nil); status != http.StatusOK {
			t.Fatalf("active GET %s status = %d, body %s", path, status, raw)
		}
	}
	if _, err := pool.Exec(context.Background(), `UPDATE languages SET active = false WHERE code = $1`, lang); err != nil {
		t.Fatalf("deactivate language: %v", err)
	}
	for _, path := range paths {
		if status, raw := apiRequest(t, app, http.MethodGet, path, "", nil); status != http.StatusNotFound {
			t.Errorf("inactive GET %s status = %d, want 404, body %s", path, status, raw)
		}
	}
}

func TestPublicAPIOmitsInactiveLanguageTranslations(t *testing.T) {
	app, pool := testApp(t)
	lang, retired := publicAPILanguage(t, pool), publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	_, group := insertPublicAPIEntry(t, pool, lang, "kept-entry", "published", &published, nil, "", "")
	retiredID, _ := insertPublicAPIEntry(t, pool, retired, "kept-entry", "published", &published, nil, "", "")
	if _, err := pool.Exec(context.Background(), `UPDATE entries SET translation_group = $1 WHERE id = $2`, group, retiredID); err != nil {
		t.Fatalf("join translation group: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE languages SET active = false WHERE code = $1`, retired); err != nil {
		t.Fatalf("deactivate language: %v", err)
	}
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/kept-entry", "", nil)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d, body %s", status, raw)
	}
	if got := decodePublicAPIBody(t, raw)["data"].(map[string]any)["translations"].([]any); len(got) != 0 {
		t.Errorf("detail translations = %v, want none", got)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?resolve_media=true&lang="+lang, "", nil)
	if status != http.StatusOK {
		t.Fatalf("list status = %d, body %s", status, raw)
	}
	for _, item := range decodePublicAPIBody(t, raw)["data"].([]any) {
		if got := item.(map[string]any)["translations"].([]any); len(got) != 0 {
			t.Errorf("list translations = %v, want none", got)
		}
	}
}

func TestPublicAPIMediaTextKeepsBlockValues(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	key := "2026/12/" + uuid.NewString() + ".png"
	if _, err := pool.Exec(context.Background(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,status)
		VALUES ($1,$2,'image.png','image/png',1,'','','sha','live')`, uuid.New(), key); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	published := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/` + key + `","alt":"A lake at dawn","caption":"block caption","width":1200,"height":800}]`
	insertPublicAPIEntry(t, pool, lang, "media-block-text", "published", &published, nil, body, "")

	for _, path := range []string{
		"/api/public/v1/entries/post/" + lang + "/media-block-text",
	} {
		token := ""
		status, raw := apiRequest(t, app, http.MethodGet, path, token, nil)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, body %s", path, status, raw)
		}
		entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
		image := entry["body"].([]any)[0].(map[string]any)
		if image["alt"] != "A lake at dawn" || image["caption"] != "block caption" {
			t.Fatalf("%s image text = alt %v caption %v, want block values", path, image["alt"], image["caption"])
		}
	}
}

func TestPublicAPIMediaTextKeepsDecorativeImageAltEmpty(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	key := "2026/12/" + uuid.NewString() + ".png"
	if _, err := pool.Exec(context.Background(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,status,blurhash,dominant_color,focal_x,focal_y)
		VALUES ($1,$2,'image.png','image/png',1,'library alt','library caption','a1b2c3d4e5f60718','live','LEHV6nWB2yk8pyo0adR*.7kCMdnj','#336699',0.25,0.75)`, uuid.New(), key); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	published := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/` + key + `","alt":"","decorative":true,"width":1200,"height":800}]`
	insertPublicAPIEntry(t, pool, lang, "decorative-media", "published", &published, nil, body, "")

	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/decorative-media", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
	image := entry["body"].([]any)[0].(map[string]any)
	assertDecorativeLibraryImage(t, image)

	// The static export builds entry pages from the list and asks it for the
	// same media text and placeholders.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?resolve_media=true&lang="+lang, "", nil)
	if status != http.StatusOK {
		t.Fatalf("list status = %d, body %s", status, raw)
	}
	var listed map[string]any
	for _, item := range decodePublicAPIBody(t, raw)["data"].([]any) {
		if item.(map[string]any)["slug"] == "decorative-media" {
			listed = item.(map[string]any)
		}
	}
	if listed == nil {
		t.Fatalf("list has no decorative-media entry: %s", raw)
	}
	assertDecorativeLibraryImage(t, listed["body"].([]any)[0].(map[string]any))
}

func assertDecorativeLibraryImage(t *testing.T, image map[string]any) {
	t.Helper()
	if image["alt"] != "" {
		t.Fatalf("decorative image alt = %v, want empty", image["alt"])
	}
	if image["caption"] != "library caption" {
		t.Fatalf("decorative image caption = %v, want library caption", image["caption"])
	}
	if image["blurhash"] != "LEHV6nWB2yk8pyo0adR*.7kCMdnj" || image["dominant_color"] != "#336699" {
		t.Fatalf("image placeholder = %v %v, want the library's", image["blurhash"], image["dominant_color"])
	}
	if image["focal_x"] != 0.25 || image["focal_y"] != 0.75 {
		t.Fatalf("image focal point = %v %v, want the library's 0.25 0.75", image["focal_x"], image["focal_y"])
	}
	if image["version"] != "a1b2c3d4" {
		t.Fatalf("image version = %v, want the first 8 hex of the file's sha256", image["version"])
	}
}

func TestPublicAPIResolvesMediaTextByLanguage(t *testing.T) {
	app, pool := testApp(t)
	translatedLang := publicAPILanguage(t, pool)
	fallbackLang := publicAPILanguage(t, pool)
	key := "2026/12/" + uuid.NewString() + ".png"
	mediaID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,status)
		VALUES ($1,$2,'image.png','image/png',1,'default alt','default caption','sha','live')`, mediaID, key); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO media_translations (media_id,lang,alt,caption) VALUES ($1,$2,'translated alt','translated caption')`, mediaID, translatedLang); err != nil {
		t.Fatalf("insert media translation: %v", err)
	}
	published := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/` + key + `","width":1200,"height":800}]`
	insertPublicAPIEntry(t, pool, translatedLang, "media-text", "published", &published, nil, body, "")
	insertPublicAPIEntry(t, pool, fallbackLang, "media-text", "published", &published, nil, body, "")

	assertText := func(path, token string, wantAlt, wantCaption string) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, token, nil)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, body %s", path, status, raw)
		}
		entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
		image := entry["body"].([]any)[0].(map[string]any)
		if image["alt"] != wantAlt || image["caption"] != wantCaption {
			t.Fatalf("%s image text = alt %v caption %v, want %q/%q", path, image["alt"], image["caption"], wantAlt, wantCaption)
		}
	}
	assertText("/api/public/v1/entries/post/"+translatedLang+"/media-text", "", "translated alt", "translated caption")
	assertText("/api/public/v1/entries/post/"+fallbackLang+"/media-text", "", "default alt", "default caption")
}
