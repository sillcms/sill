package httpapi

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
)

type queryCounter struct{ n atomic.Int64 }

func (q *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.n.Add(1)
	return ctx
}

func (q *queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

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
	notifier := testNotifier{}
	app := New(Deps{
		Pool:        traced,
		Store:       content.NewStore(traced, notifier),
		Redirects:   redirects.NewStore(traced, notifier),
		Menus:       menus.NewStore(traced, notifier),
		Terms:       terms.NewStore(traced, notifier),
		Auth:        auth.NewStore(traced),
		PublicToken: "public-token-123456",
		SiteURL:     "https://example.test",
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
