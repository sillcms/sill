package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type queryCounter struct{ n atomic.Int64 }

func (q *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.n.Add(1)
	return ctx
}

func (q *queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A batch counts as one query: a query with a time limit goes out as one.
func (q *queryCounter) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	q.n.Add(1)
	return ctx
}

func (q *queryCounter) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (q *queryCounter) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

type mediaTextQueryCounter struct{ n atomic.Int64 }

// mediaTextQuery matches the batch read resolveEntryMedia runs. The share
// image version is a subquery inside the one entries query, not this read.
var mediaTextQuery = regexp.MustCompile(`(?i)\bstorage_key\s*,\s*coalesce\s*\(\s*mt\.alt`)

func (q *mediaTextQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if mediaTextQuery.MatchString(data.SQL) {
		q.n.Add(1)
	}
	return ctx
}

func (q *mediaTextQueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPublicEntryListsDoNotResolveMediaText(t *testing.T) {
	_, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	key := "2026/12/" + uuid.NewString() + ".png"
	if _, err := pool.Exec(context.Background(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,status)
		VALUES ($1,$2,'image.png','image/png',1,'library alt','library caption','sha','live')`, uuid.New(), key); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/` + key + `","width":1200,"height":800}]`
	entryID, _ := insertPublicAPIEntry(t, pool, lang, "listed-media-entry", "published", &published, nil, body, "")
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'listed-media', 'Listed media', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entryID, termID); err != nil {
		t.Fatalf("link term: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(pool.Config().ConnString())
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	counter := &mediaTextQueryCounter{}
	cfg.ConnConfig.Tracer = counter
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)
	notifier := &testdb.Notifier{}
	app := New(Deps{
		Pool:      traced,
		Store:     content.NewStore(traced, notifier),
		Redirects: redirects.NewStore(traced, notifier),
		Menus:     menus.NewStore(traced, notifier),
		Terms:     terms.NewStore(traced, notifier),
		Media:     media.NewStore(traced, nil, notifier, nil),
		Auth:      auth.NewStore(traced),
		SiteURL:   "https://example.test",
	})

	for _, tc := range []struct {
		path string
		want int64
	}{
		{"/api/public/v1/entries?lang=" + lang, 0},
		{"/api/public/v1/terms/tag/" + lang + "/listed-media/entries", 0},
		// The positive control proves the tracer still catches the batch read.
		{"/api/public/v1/entries?resolve_media=true&lang=" + lang, 1},
	} {
		counter.n.Store(0)
		status, raw := apiRequest(t, app, http.MethodGet, tc.path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, body %s", tc.path, status, raw)
		}
		if got := counter.n.Load(); got != tc.want {
			t.Fatalf("%s media text queries = %d, want %d", tc.path, got, tc.want)
		}
	}
}

func TestPublicEntryDetailQueryCount(t *testing.T) {
	_, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id, _ := insertPublicAPIEntry(t, pool, lang, "counted-entry", "published", &published, nil, "", "")
	termID := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'counted', 'Counted', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
		t.Fatalf("link term: %v", err)
	}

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
	notifier := &testdb.Notifier{}
	app := New(Deps{
		Pool:      traced,
		Store:     content.NewStore(traced, notifier),
		Redirects: redirects.NewStore(traced, notifier),
		Menus:     menus.NewStore(traced, notifier),
		Terms:     terms.NewStore(traced, notifier),
		Auth:      auth.NewStore(traced),
		SiteURL:   "https://example.test",
	})

	// Languages, the entry with its terms, and its translations.
	const want = 3
	counter.n.Store(0)
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/counted-entry", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, raw)
	}
	if got := counter.n.Load(); got != want {
		t.Fatalf("queries = %d, want %d", got, want)
	}
	entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
	termsOut := entry["terms"].([]any)
	if len(termsOut) != 1 || termsOut[0].(map[string]any)["id"] != termID.String() {
		t.Fatalf("terms = %v, want %s", termsOut, termID)
	}
}
