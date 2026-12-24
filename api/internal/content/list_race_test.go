package content_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

type deleteBeforeCounts struct {
	delete func()
	fired  bool
}

func (d *deleteBeforeCounts) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "WITH base AS MATERIALIZED") && d.delete != nil {
		d.fired = true
		d.delete()
		d.delete = nil
	}
	return ctx
}

func (d *deleteBeforeCounts) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// An entry deleted between the page and the count must not hide that an older
// one is left.
func TestListPageKeepsTheCursorWhenAnEntryGoesMidRead(t *testing.T) {
	pool := testdb.Open(t)
	for _, slug := range []string{"oldest", "middle", "newest"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, created_at)
			VALUES (gen_random_uuid(), 'post', $1, 'en', gen_random_uuid(), 'draft', $1,
				now() - (CASE $1 WHEN 'oldest' THEN 3 WHEN 'middle' THEN 2 ELSE 1 END) * interval '1 day')`, slug); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("parse test database URL")
	}
	cfg.ConnConfig.Tracer = &deleteBeforeCounts{delete: func() {
		if _, err := pool.Exec(t.Context(), `DELETE FROM entries WHERE slug = 'newest'`); err != nil {
			t.Error(err)
		}
	}}
	traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)
	tracer := cfg.ConnConfig.Tracer.(*deleteBeforeCounts)

	page, err := content.NewStore(traced, &testdb.Notifier{}).ListPage(t.Context(), content.ListFilter{Sort: "-created_at", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 2 || page.NextCursor == nil || page.Remaining != 1 {
		t.Fatalf("entries = %d, next = %v, remaining = %d, want 2 entries, a cursor and 1", len(page.Data), page.NextCursor, page.Remaining)
	}
	if !tracer.fired {
		t.Fatal("the query tracer never fired; the test did not delete an entry mid-read")
	}
}
