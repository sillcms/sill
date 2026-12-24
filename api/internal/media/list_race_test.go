package media

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

type uploadBeforePage struct{ upload func() }

func (u *uploadBeforePage) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "m.storage_key") && strings.Contains(data.SQL, "LIMIT $12") && u.upload != nil {
		u.upload()
		u.upload = nil
	}
	return ctx
}

func (u *uploadBeforePage) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A file uploaded between the count and the page must not hide that an older
// one is left.
func TestListPageKeepsTheCursorWhenAFileArrivesMidRead(t *testing.T) {
	pool := testdb.Open(t)
	insert := func() {
		insertTextMedia(t, pool, "2026/12/"+uuid.NewString()+".png", "", "")
	}
	insert()
	insert()
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("parse test database URL")
	}
	tracer := &uploadBeforePage{upload: insert}
	cfg.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)

	page, err := textStore(traced).ListPage(t.Context(), ListFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.NextCursor == nil || page.Remaining != 1 {
		t.Fatalf("items = %d, next = %v, remaining = %d, want 2 items, a cursor and 1", len(page.Items), page.NextCursor, page.Remaining)
	}
}
