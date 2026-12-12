package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"strings"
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

type mediaQueryCounter struct{ n atomic.Int64 }

// mediaTableRef matches a read of the media tables, not columns such as cover_media_id.
var mediaTableRef = regexp.MustCompile(`(?i)\b(from|join)\s+media(_translations|_past_keys)?\b`)

func (q *mediaQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if mediaTableRef.MatchString(data.SQL) {
		q.n.Add(1)
	}
	return ctx
}

func (q *mediaQueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The plain entry list skips media; the lists the site renders from (the
// static export's resolve_media list and the term archive) resolve it in one
// query per page, past-key sizes included, so a link to a replaced file comes
// back at its current key and size.
func TestPublicEntryListsResolveMediaInOneQuery(t *testing.T) {
	_, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	id := uuid.New()
	oldKey, newKey := "2026/12/"+id.String()+".png", "2026/12/"+id.String()+"-2.png"
	if _, err := pool.Exec(context.Background(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,status,width,height)
		VALUES ($1,$2,'image.png','image/png',1,'library alt','library caption','sha','live',1200,800)`, id, newKey); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO media_past_keys (storage_key, media_id, width, height) VALUES ($1,$2,600,400)`, oldKey, id); err != nil {
		t.Fatalf("insert past key: %v", err)
	}
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := `[{"_type":"image","src":"/media/` + oldKey + `","width":600,"height":400}]`
	seo := `{"og_image":"/media/` + oldKey + `"}`
	entryID, _ := insertPublicAPIEntry(t, pool, lang, "listed-media-entry", "published", &published, nil, body, seo)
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
	counter := &mediaQueryCounter{}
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
		Media:     media.NewStore(traced, nil, notifier),
		Auth:      auth.NewStore(traced),
		SiteURL:   "https://example.test",
	})

	for _, tc := range []struct {
		path    string
		queries int64
	}{
		{"/api/public/v1/entries?lang=" + lang, 0},
		{"/api/public/v1/entries?resolve_media=true&lang=" + lang, 1},
		{"/api/public/v1/terms/tag/" + lang + "/listed-media/entries", 1},
	} {
		counter.n.Store(0)
		status, raw := apiRequest(t, app, http.MethodGet, tc.path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, body %s", tc.path, status, raw)
		}
		if got := counter.n.Load(); got != tc.queries {
			t.Errorf("%s media queries = %d, want %d", tc.path, got, tc.queries)
		}
		if tc.queries == 0 {
			continue
		}
		out := string(raw)
		if strings.Contains(out, oldKey) || strings.Count(out, newKey) != 2 || !strings.Contains(out, `"width":1200`) {
			t.Errorf("%s body = %s, want image and og_image on %s at 1200 wide", tc.path, out, newKey)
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
