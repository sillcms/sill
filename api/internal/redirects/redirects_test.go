package redirects

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

type countingNotifier struct {
	calls int
	tags  [][]string
}

func (n *countingNotifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	for _, tag := range tags {
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_tags (tag) VALUES ($1)
			ON CONFLICT (tag) DO UPDATE SET changed_at = now()`, tag); err != nil {
			return err
		}
	}
	n.calls++
	n.tags = append(n.tags, append([]string{}, tags...))
	return nil
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func token() string { return strings.ReplaceAll(uuid.NewString(), "-", "")[:16] }

func TestEntryPath(t *testing.T) {
	langs := []Language{
		{Code: "en", IsDefault: true},
		{Code: "de", URLPrefix: "de"},
	}
	tests := []struct {
		name  string
		entry EntryRef
		want  string
	}{
		{"default home", EntryRef{Type: "page", Slug: "home", Lang: "en"}, "/"},
		{"default page", EntryRef{Type: "page", Slug: "about", Lang: "en"}, "/about/"},
		{"default post", EntryRef{Type: "post", Slug: "hello", Lang: "en"}, "/blog/hello/"},
		{"prefixed home", EntryRef{Type: "page", Slug: "home", Lang: "de"}, "/de/"},
		{"prefixed page", EntryRef{Type: "page", Slug: "about", Lang: "de"}, "/de/about/"},
		{"prefixed post", EntryRef{Type: "post", Slug: "hallo", Lang: "de"}, "/de/blog/hallo/"},
		{"unknown language", EntryRef{Type: "page", Slug: "about", Lang: "fr"}, "/about/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EntryPath(tt.entry, langs); got != tt.want {
				t.Fatalf("EntryPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestInputValidation(t *testing.T) {
	valid := Input{SourcePath: "/old/", Target: "/new/", Status: 301}
	tests := []struct {
		name string
		in   Input
		ok   bool
	}{
		{"relative target", valid, true},
		{"absolute https target", Input{SourcePath: "/old/", Target: "https://example.com/new", Status: 302}, true},
		{"absolute http target", Input{SourcePath: "/old/", Target: "http://example.com/new", Status: 307}, true},
		{"gone status", Input{SourcePath: "/old/", Target: "/", Status: 410}, true},
		{"legal status", Input{SourcePath: "/old/", Target: "/", Status: 451}, true},
		{"source without slash", Input{SourcePath: "old", Target: "/new/", Status: 301}, false},
		{"source with control", Input{SourcePath: "/old\n", Target: "/new/", Status: 301}, false},
		{"protocol relative source", Input{SourcePath: "//example.com/x", Target: "/new/", Status: 301}, false},
		{"backslash source", Input{SourcePath: "/\\evil.com", Target: "/new/", Status: 301}, false},
		{"backslash target", Input{SourcePath: "/old/", Target: "/\\evil.com", Status: 301}, false},
		{"bare target", Input{SourcePath: "/old/", Target: "new", Status: 301}, false},
		{"ftp target", Input{SourcePath: "/old/", Target: "ftp://example.com/new", Status: 301}, false},
		{"schemeless URL target", Input{SourcePath: "/old/", Target: "//example.com/new", Status: 301}, false},
		{"hostless URL target", Input{SourcePath: "/old/", Target: "https://", Status: 301}, false},
		{"target with space", Input{SourcePath: "/old/", Target: "/new path/", Status: 301}, false},
		{"bad status", Input{SourcePath: "/old/", Target: "/new/", Status: 308}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.in.validate()
			if tt.ok && err != nil {
				t.Fatalf("validate() unexpected error: %v", err)
			}
			if !tt.ok && err == nil {
				t.Fatal("validate() expected an error")
			}
		})
	}
}

func TestValidateNotFoundPath(t *testing.T) {
	tests := []struct {
		path string
		ok   bool
	}{
		{"/", true},
		{"/missing?x=1", true},
		{"/" + strings.Repeat("a", 499), true},
		{"missing", false},
		{"/" + strings.Repeat("a", 500), false},
		{"/bad\npath", false},
		{"/bad\x00path", false},
	}
	for _, tt := range tests {
		err := ValidateNotFoundPath(tt.path)
		if tt.ok && err != nil {
			t.Errorf("ValidateNotFoundPath(%q) unexpected error: %v", tt.path, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("ValidateNotFoundPath(%q) expected an error", tt.path)
		}
	}
}

func TestStoreCreateUpdateDeleteAndNotify(t *testing.T) {
	pool := testPool(t)
	notify := &countingNotifier{}
	store := NewStore(pool, notify)
	source := "/old-" + token() + "/"
	target := "/new-" + token() + "/"

	r, err := store.Create(context.Background(), Input{SourcePath: source, Target: target, Status: 301})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if r.ID == uuid.Nil || r.SourcePath != source || r.Target != target || r.Status != 301 {
		t.Fatalf("unexpected redirect: %+v", r)
	}
	if notify.calls != 1 {
		t.Fatalf("notifier calls after create = %d, want 1", notify.calls)
	}
	if len(notify.tags) != 1 || len(notify.tags[0]) != 1 || notify.tags[0][0] != "site" {
		t.Fatalf("redirect create tags = %#v, want exactly site", notify.tags)
	}
	if _, err := store.Create(context.Background(), Input{SourcePath: source, Target: "/elsewhere/", Status: 301}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create error = %v, want ErrConflict", err)
	}

	updated, err := store.Update(context.Background(), r.ID, Input{SourcePath: source, Target: "https://example.com/new", Status: 302})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Target != "https://example.com/new" || updated.Status != 302 {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if notify.calls != 2 {
		t.Fatalf("notifier calls after update = %d, want 2", notify.calls)
	}

	got, err := store.Get(context.Background(), r.ID)
	if err != nil || got.SourcePath != source {
		t.Fatalf("get = %+v, %v", got, err)
	}
	list, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, item := range list {
		if item.ID == r.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created redirect missing from list")
	}

	if err := store.Delete(context.Background(), r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if notify.calls != 3 {
		t.Fatalf("notifier calls after delete = %d, want 3", notify.calls)
	}
	if _, err := store.Get(context.Background(), r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete error = %v, want not found", err)
	}
}

func TestNotFoundLogUpsert(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &countingNotifier{})
	path := "/missing-" + token() + "/"

	first, err := store.RecordNotFound(context.Background(), path)
	if err != nil {
		t.Fatalf("first hit: %v", err)
	}
	second, err := store.RecordNotFound(context.Background(), path)
	if err != nil {
		t.Fatalf("second hit: %v", err)
	}
	if first.Hits != 1 || second.Hits != 2 {
		t.Fatalf("hits = %d then %d, want 1 then 2", first.Hits, second.Hits)
	}
	if second.FirstSeen.Before(first.FirstSeen) || second.LastSeen.Before(second.FirstSeen) {
		t.Fatalf("unexpected timestamps: first %+v second %+v", first, second)
	}

	topPath := "/missing-top-" + token() + "/"
	var maxHits int64
	if err := pool.QueryRow(context.Background(), `SELECT coalesce(max(hits), 0) FROM not_found_log`).Scan(&maxHits); err != nil {
		t.Fatalf("read max hits: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO not_found_log (path, hits) VALUES ($1, $2)`, topPath, maxHits+1); err != nil {
		t.Fatalf("seed top hit: %v", err)
	}
	list, err := store.ListNotFound(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) == 0 || list[0].Path != topPath || list[0].Hits != maxHits+1 {
		t.Fatalf("top hit = %+v, want path %q with %d hits", list, topPath, maxHits+1)
	}
	if _, err := store.RecordNotFound(context.Background(), "missing"); err == nil {
		t.Fatal("invalid path accepted")
	}
}

func TestEntryMoveBackAndForthNeverLoops(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	a, b, c := "a-"+token(), "b-"+token(), "c-"+token()
	move := func(from, to string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := RecordEntryMoveTx(ctx, tx, EntryRef{Type: "page", Slug: from, Lang: "en"}, EntryRef{Type: "page", Slug: to, Lang: "en"}); err != nil {
			t.Fatalf("move %s -> %s: %v", from, to, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	target := func(slug string) string {
		t.Helper()
		var out string
		err := pool.QueryRow(ctx, `SELECT target FROM redirects WHERE source_path = $1`, "/"+slug+"/").Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	move(a, b)
	move(b, a) // back again: the page lives at a, so a must not redirect anywhere
	if got := target(a); got != "" {
		t.Fatalf("redirect away from the live path a: %q", got)
	}
	if got := target(b); got != "/"+a+"/" {
		t.Fatalf("b target = %q, want /%s/", got, a)
	}

	move(a, c) // chain: b pointed at a, must now point straight at c
	if got := target(b); got != "/"+c+"/" {
		t.Fatalf("b target after second move = %q, want /%s/", got, c)
	}
	if got := target(a); got != "/"+c+"/" {
		t.Fatalf("a target = %q, want /%s/", got, c)
	}
}
