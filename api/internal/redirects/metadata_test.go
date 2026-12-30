package redirects

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/testdb"
)

func TestTableLookup(t *testing.T) {
	table := NewTable([]Redirect{
		{SourcePath: "/blog/exact/", Target: "/exact/", Status: 301},
		{SourcePath: "/blog/*", Target: "/posts/:splat", Status: 301},
		{SourcePath: "/blog/:slug/", Target: "/articles/:slug/", Status: 302},
		{SourcePath: "/blog/:year/:slug/", Target: "/archive/:year/:slug/", Status: 307},
		{SourcePath: "/:lang/docs/*", Target: "https://docs.example.com/:lang/:splat", Status: 302},
		{SourcePath: "/:lang/docs/v1/*", Target: "/:lang/v1/:splat", Status: 301},
	})
	tests := []struct {
		path, source, target string
	}{
		{"/blog/exact/", "/blog/exact/", "/exact/"},
		{"/blog/hello/", "/blog/:slug/", "/articles/hello/"},
		{"/blog/2024/hello/", "/blog/:year/:slug/", "/archive/2024/hello/"},
		{"/blog/a/b/c/", "/blog/*", "/posts/a/b/c/"},
		{"/blog/", "/blog/*", "/posts/"},
		{"/de/docs/intro/", "/:lang/docs/*", "https://docs.example.com/de/intro/"},
		{"/de/docs/v1/intro/", "/:lang/docs/*", "https://docs.example.com/de/v1/intro/"},
	}
	for _, tt := range tests {
		r, target, ok := table.Lookup(tt.path)
		if !ok || r.SourcePath != tt.source || target != tt.target {
			t.Errorf("Lookup(%q) = %q -> %q, %v; want %q -> %q", tt.path, r.SourcePath, target, ok, tt.source, tt.target)
		}
	}
	for _, path := range []string{"/blog", "/blogs/x/", "/de/doc/x/"} {
		if r, _, ok := table.Lookup(path); ok {
			t.Errorf("Lookup(%q) matched %q, want no rule", path, r.SourcePath)
		}
	}
}

func TestTableFollowReportsLoops(t *testing.T) {
	table := NewTable([]Redirect{
		{SourcePath: "/a/", Target: "/b/", Status: 301},
		{SourcePath: "/b/", Target: "/c/?x=1", Status: 302},
		{SourcePath: "/c/", Target: "/a/", Status: 301},
		{SourcePath: "/d/", Target: "/e/", Status: 301},
		{SourcePath: "/e/", Target: "https://example.com/", Status: 301},
	})
	hops, loop := table.Follow("/a/")
	if !loop || len(hops) != 3 {
		t.Fatalf("Follow(/a/) = %d hops, loop %v; want 3 hops and a loop", len(hops), loop)
	}
	hops, loop = table.Follow("/d/")
	if loop || len(hops) != 2 || hops[1].Target != "https://example.com/" {
		t.Fatalf("Follow(/d/) = %+v, loop %v; want two hops ending outside the site", hops, loop)
	}
}

func TestEntryRefForPath(t *testing.T) {
	langs := []Language{{Code: "en", IsDefault: true}, {Code: "de", URLPrefix: "de"}}
	tests := []struct {
		path string
		want EntryRef
		ok   bool
	}{
		{"/", EntryRef{Type: "page", Slug: "home", Lang: "en"}, true},
		{"/about/", EntryRef{Type: "page", Slug: "about", Lang: "en"}, true},
		{"/about", EntryRef{Type: "page", Slug: "about", Lang: "en"}, true},
		{"/blog/hello/", EntryRef{Type: "post", Slug: "hello", Lang: "en"}, true},
		{"/de/", EntryRef{Type: "page", Slug: "home", Lang: "de"}, true},
		{"/de/blog/hallo/", EntryRef{Type: "post", Slug: "hallo", Lang: "de"}, true},
		{"/a/b/", EntryRef{}, false},
		{"/blog/", EntryRef{}, false},
		{"/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA/", EntryRef{Type: "page", Slug: "معلومات", Lang: "en"}, true},
		{"/blog/%d7%a9%d7%9c%d7%95%d7%9d/", EntryRef{Type: "post", Slug: "שלום", Lang: "en"}, true},
		{"/de/blog/%D0%BF%D1%80%D0%B8%D0%B2%D0%B5%D1%82/", EntryRef{Type: "post", Slug: "привет", Lang: "de"}, true},
		{"/de/blog/%D0%9F%D1%80%D0%B8%D0%B2%D0%B5%D1%82/", EntryRef{}, false}, // uppercase is another spelling, not the address
		{"/blog/caf%C3%A9/", EntryRef{Type: "post", Slug: "café", Lang: "en"}, true},
		{"/blog/%2561/", EntryRef{}, false},
	}
	for _, tt := range tests {
		got, ok := EntryRefAtPath(tt.path, langs)
		if ok != tt.ok || got != tt.want {
			t.Errorf("EntryRefAtPath(%q) = %+v, %v; want %+v, %v", tt.path, got, ok, tt.want, tt.ok)
		}
	}
}

func TestParseCSV(t *testing.T) {
	rows, err := ParseCSV(strings.NewReader("source_path,target,status\n/a/,/b/,302\n /c/, /d/\nnot-a-path,/e/,abc\n"))
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	want := []Input{
		{SourcePath: "/a/", Target: "/b/", Status: 302},
		{SourcePath: "/c/", Target: "/d/", Status: 301},
		{SourcePath: "not-a-path", Target: "/e/", Status: 0},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("ParseCSV = %+v, want %+v", rows, want)
	}
	if _, err := ParseCSV(strings.NewReader("\"/a/,/b/\n")); err == nil {
		t.Fatal("ParseCSV accepted an unterminated quote")
	}
}

func createdBy(t *testing.T, store *Store) (*uuid.UUID, string) {
	t.Helper()
	id := uuid.New()
	name := "Redirect Editor " + token()
	if _, err := store.pool.Exec(context.Background(), `INSERT INTO users (id, email, name, role)
		VALUES ($1, $2, $3, 'editor')`, id, token()+"@example.test", name); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &id, name
}

func TestStoreSavesMetadataAndRejectsLoops(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	user, name := createdBy(t, store)
	base := "/meta-" + token()

	saved, err := store.Create(ctx, Input{SourcePath: base + "/:year/:slug/", Target: base + "/archive/:year/:slug/", Status: 301}, user)
	if err != nil {
		t.Fatalf("create pattern: %v", err)
	}
	r := saved.Redirect
	if r.MatchKind != MatchPattern || !slices.Equal(r.Params, []string{"year", "slug"}) ||
		r.CreatedBy == nil || *r.CreatedBy != *user || r.CreatedByName == nil || *r.CreatedByName != name || r.EntryID != nil {
		t.Fatalf("pattern redirect metadata = %+v", r)
	}
	if saved.Check.Rule == nil || saved.Check.Rule.ID != r.ID || saved.Check.Target != base+"/archive/year/slug/" {
		t.Fatalf("pattern check = %+v, want the rule itself on its sample path", saved.Check)
	}

	exact, err := store.Create(ctx, Input{SourcePath: base + "/a/", Target: base + "/b/", Status: 301}, nil)
	if err != nil {
		t.Fatalf("create exact: %v", err)
	}
	if exact.Redirect.MatchKind != MatchExact || len(exact.Redirect.Params) != 0 || exact.Redirect.CreatedBy != nil {
		t.Fatalf("exact redirect metadata = %+v", exact.Redirect)
	}

	_, err = store.Create(ctx, Input{SourcePath: base + "/b/", Target: base + "/a/", Status: 302}, nil)
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "target" {
		t.Fatalf("loop create error = %v, want ValidationError on target", err)
	}
	if _, err := store.Create(ctx, Input{SourcePath: base + "/b/", Target: base + "/a/", Status: 410}, nil); err != nil {
		t.Fatalf("a 410 never loops, create error = %v", err)
	}
	_, err = store.Update(ctx, exact.Redirect.ID, Input{SourcePath: base + "/a/", Target: base + "/2024/x/", Status: 301})
	if err != nil {
		t.Fatalf("update into pattern: %v", err)
	}
	_, err = store.Create(ctx, Input{SourcePath: base + "/archive/:year/:slug/", Target: base + "/a/", Status: 301}, nil)
	if !errors.As(err, &v) {
		t.Fatalf("pattern loop create error = %v, want ValidationError", err)
	}
}

func TestStoreListPageFiltersAndTotals(t *testing.T) {
	pool := testPool(t)
	testdb.Reset(t, pool)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	for _, in := range []Input{
		{SourcePath: "/old_shop/", Target: "/shop/", Status: 301},
		{SourcePath: "/oldxshop/", Target: "/shop/", Status: 301},
		{SourcePath: "/docs/*", Target: "https://docs.example.com/:splat", Status: 302},
		{SourcePath: "/gone/", Target: "/", Status: 410},
	} {
		if _, err := store.Create(ctx, in, nil); err != nil {
			t.Fatalf("create %s: %v", in.SourcePath, err)
		}
	}
	tests := []struct {
		f     Filter
		paths []string
	}{
		{Filter{Query: "old_"}, []string{"/old_shop/"}},
		{Filter{Query: "DOCS.example"}, []string{"/docs/*"}},
		{Filter{Match: MatchPattern}, []string{"/docs/*"}},
		{Filter{Status: 410}, []string{"/gone/"}},
		{Filter{Query: "shop", Match: MatchExact, Limit: 1, Offset: 1}, []string{"/oldxshop/"}},
	}
	for _, tt := range tests {
		if tt.f.Limit == 0 {
			tt.f.Limit = 50
		}
		list, totals, err := store.ListPage(ctx, tt.f)
		if err != nil {
			t.Fatalf("ListPage(%+v): %v", tt.f, err)
		}
		var got []string
		for _, r := range list {
			got = append(got, r.SourcePath)
		}
		if !slices.Equal(got, tt.paths) {
			t.Errorf("ListPage(%+v) = %v, want %v", tt.f, got, tt.paths)
		}
		if totals.All != 4 || totals.Exact != 3 || totals.Pattern != 1 {
			t.Errorf("ListPage(%+v) totals = %+v, want all 4, exact 3, pattern 1", tt.f, totals)
		}
	}
	_, totals, err := store.ListPage(ctx, Filter{Query: "shop", Limit: 1})
	if err != nil || totals.Total != 2 {
		t.Fatalf("filtered total = %+v, %v; want 2", totals, err)
	}
	var v ValidationError
	if _, _, err := store.ListPage(ctx, Filter{Match: "regex", Limit: 50}); !errors.As(err, &v) || v.Field != "match" {
		t.Fatalf("unknown match error = %v, want ValidationError on match", err)
	}
	if _, _, err := store.ListPage(ctx, Filter{Status: 308, Limit: 50}); !errors.As(err, &v) || v.Field != "type" {
		t.Fatalf("unknown type error = %v, want ValidationError on type", err)
	}
}

func TestStoreTestReportsWinnerEntryAndLoop(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	slug := "redirect-target-" + token()
	entryID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'page', $2, 'en', $1, 'draft', 'Target')`, entryID, slug); err != nil {
		t.Fatalf("create entry: %v", err)
	}
	base := "/test-" + token()
	if _, err := store.Create(ctx, Input{SourcePath: base + "/*", Target: "/" + slug + "/", Status: 301}, nil); err != nil {
		t.Fatalf("create: %v", err)
	}

	res, err := store.Test(ctx, TestInput{Path: base + "/anything/"})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if res.Rule == nil || res.Rule.SourcePath != base+"/*" || res.Destination != "/"+slug+"/" || res.Loop {
		t.Fatalf("Test result = %+v", res)
	}
	if res.TargetEntry == nil || res.TargetEntry.ID != entryID || res.TargetEntry.Status != "draft" || res.TargetEntry.Published {
		t.Fatalf("target entry = %+v, want the draft page", res.TargetEntry)
	}

	res, err = store.Test(ctx, TestInput{Path: "/" + slug + "/", Rule: &Input{SourcePath: "/" + slug + "/", Target: base + "/x/", Status: 302}})
	if err != nil {
		t.Fatalf("Test with rule: %v", err)
	}
	if !res.Loop || len(res.Chain) != 2 || res.TargetEntry != nil {
		t.Fatalf("candidate loop result = %+v, want a two-hop loop", res)
	}

	var v ValidationError
	if _, err := store.Test(ctx, TestInput{Path: "x"}); !errors.As(err, &v) || v.Field != "path" {
		t.Fatalf("bad path error = %v, want ValidationError on path", err)
	}
	if _, err := store.Test(ctx, TestInput{Path: "/", Rule: &Input{SourcePath: "/a/", Target: "nope", Status: 301}}); !errors.As(err, &v) || v.Field != "rule.target" {
		t.Fatalf("bad rule error = %v, want ValidationError on rule.target", err)
	}
}

func TestStoreTestSaysWhetherAnImportedRuleApplies(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	slug := "imported-" + token()
	path, target := "/"+slug+"/", "/moved-"+token()+"/"
	spelled := "/" + slug + "%09/"
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := store.CreateExactTx(ctx, tx, Input{SourcePath: path, Target: target, Status: 301})
		return err
	})
	if err != nil {
		t.Fatalf("create imported redirect: %v", err)
	}
	from := "/from-" + token() + "/"
	if _, err := store.Create(ctx, Input{SourcePath: from, Target: path, Status: 301}, nil); err != nil {
		t.Fatalf("create redirect: %v", err)
	}

	check := func(state, start string, hops int, destination string) TestResult {
		t.Helper()
		res, err := store.Test(ctx, TestInput{Path: start})
		if err != nil {
			t.Fatalf("%s: test %s: %v", state, start, err)
		}
		if len(res.Chain) != hops || res.Destination != destination || res.Loop {
			t.Errorf("%s: test %s = %d hops to %q, want %d to %q", state, start, len(res.Chain), res.Destination, hops, destination)
		}
		return res
	}
	res := check("no page", path, 1, target)
	if res.Rule == nil || !res.Rule.OnlyWhenMissing || res.SourceEntry != nil {
		t.Errorf("no page: rule %+v, source entry %+v; want the imported rule and no entry", res.Rule, res.SourceEntry)
	}

	if res = check("no page", spelled, 1, target); res.Rule == nil {
		t.Errorf("no page: rule for %s = none, want the imported rule", spelled)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'page', $2, 'en', $1, 'draft', 'Here')`, uuid.New(), slug); err != nil {
		t.Fatal(err)
	}
	res = check("draft page", path, 1, target)
	if res.SourceEntry == nil || res.SourceEntry.Published {
		t.Errorf("draft page: source entry = %+v, want the draft", res.SourceEntry)
	}

	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'published', published_at = now() WHERE slug = $1`, slug); err != nil {
		t.Fatal(err)
	}
	res = check("published page", path, 0, path)
	if res.Rule == nil || res.Target != target || res.SourceEntry == nil || !res.SourceEntry.Published {
		t.Errorf("published page: rule %+v, source entry %+v; want both", res.Rule, res.SourceEntry)
	}
	if res = check("published page", spelled, 0, spelled); res.SourceEntry == nil {
		t.Errorf("published page: source entry at %s = none, want the page", spelled)
	}
	// A definite rule still fires, and ends on the page the imported rule yields to.
	if res = check("published page", from, 1, path); res.SourceEntry != nil {
		t.Errorf("definite rule: source entry = %+v, want none", res.SourceEntry)
	}
}

func TestStoreImport(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := context.Background()
	user, _ := createdBy(t, store)
	base := "/import-" + token()
	if _, err := store.Create(ctx, Input{SourcePath: base + "/taken/", Target: "/", Status: 301}, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	rows := []Input{
		{SourcePath: base + "/a/", Target: "/x/", Status: 301},
		{SourcePath: base + "/taken/", Target: "/y/", Status: 301},
		{SourcePath: "no-slash", Target: "/z/", Status: 301},
		{SourcePath: base + "/a/", Target: "/other/", Status: 301},
		{SourcePath: base + "/b/", Target: base + "/c/", Status: 301},
		{SourcePath: base + "/c/", Target: base + "/b/", Status: 301},
	}
	want := []string{RowReady, RowExists, RowInvalid, RowExists, RowReady, RowInvalid}

	results, err := store.Import(ctx, rows, user, true)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for i, res := range results {
		if res.Row != i+1 || res.Result != want[i] {
			t.Errorf("dry-run row %d = %+v, want %s", i+1, res, want[i])
		}
	}
	if results[2].Field != "source_path" || results[5].Field != "target" {
		t.Errorf("invalid rows = %+v / %+v, want source_path and target fields", results[2], results[5])
	}
	calls := len(notify.Calls())
	if _, err := store.GetBySourcePath(ctx, base+"/a/"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dry run saved a row: %v", err)
	}

	results, err = store.Import(ctx, rows, user, false)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if results[0].Result != RowCreated || results[0].ID == nil || results[4].Result != RowCreated {
		t.Fatalf("import results = %+v", results)
	}
	if len(notify.Calls()) != calls+1 {
		t.Fatalf("notifier calls = %d, want one more than %d", len(notify.Calls()), calls)
	}
	got, err := store.Get(ctx, *results[0].ID)
	if err != nil || got.Target != "/x/" || got.CreatedBy == nil || *got.CreatedBy != *user {
		t.Fatalf("imported redirect = %+v, %v", got, err)
	}

	var buf bytes.Buffer
	if err := store.WriteCSV(ctx, &buf); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if !strings.HasPrefix(buf.String(), "source_path,target,status\n") || !strings.Contains(buf.String(), base+"/a/,/x/,301\n") {
		t.Fatalf("export = %q", buf.String())
	}
	exported, err := ParseCSV(&buf)
	if err != nil || !slices.Contains(exported, Input{SourcePath: base + "/a/", Target: "/x/", Status: 301}) {
		t.Fatalf("export does not parse back: %v", err)
	}

	var v ValidationError
	if _, err := store.Import(ctx, nil, nil, true); !errors.As(err, &v) {
		t.Fatalf("empty import error = %v, want ValidationError", err)
	}
}

func TestHitCounterFlushesThirtyDays(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	saved, err := store.Create(ctx, Input{SourcePath: "/hits-" + token() + "/", Target: "/", Status: 301}, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := saved.Redirect.ID
	if _, err := pool.Exec(ctx, `INSERT INTO redirect_hit_days (redirect_id, day, hits)
		VALUES ($1, current_date - 29, 5), ($1, current_date - 30, 100)`, id); err != nil {
		t.Fatalf("seed old hits: %v", err)
	}
	counter := NewHitCounter(pool)
	counter.RecordHit(id)
	counter.RecordHit(id)
	counter.RecordHit(uuid.New())
	if err := counter.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	counter.RecordHit(id)
	if err := counter.Flush(ctx); err != nil {
		t.Fatalf("second flush: %v", err)
	}
	got, err := store.Get(ctx, id)
	if err != nil || got.Hits30d != 8 {
		t.Fatalf("hits_30d = %d, %v; want 3 today plus 5 from 29 days ago", got.Hits30d, err)
	}
	var days int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM redirect_hit_days WHERE redirect_id = $1`, id).Scan(&days); err != nil || days != 2 {
		t.Fatalf("hit day rows = %d, %v; want the 30-day-old row pruned", days, err)
	}
}

func TestCheckLoopFollowsConcreteRulesAPatternReaches(t *testing.T) {
	list := []Redirect{{SourcePath: "/new/x/", Target: "/old/x/", Status: 301}}
	err := checkLoop(list, uuid.Nil, Input{SourcePath: "/old/*", Target: "/new/:splat", Status: 301})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "target" {
		t.Fatalf("checkLoop = %v, want a loop through /new/x/", err)
	}
	list = []Redirect{{SourcePath: "/old/*", Target: "/new/:splat", Status: 301}}
	if err := checkLoop(list, uuid.Nil, Input{SourcePath: "/new/x/", Target: "/old/x/", Status: 301}); !errors.As(err, &v) {
		t.Fatalf("checkLoop for the exact rule = %v, want a loop through /old/*", err)
	}
	if err := checkLoop(list, uuid.Nil, Input{SourcePath: "/new/x/", Target: "/elsewhere/x/", Status: 301}); err != nil {
		t.Fatalf("checkLoop without a loop = %v", err)
	}
}

func TestFollowIncludesTrailingSlashRedirect(t *testing.T) {
	table := NewTable([]Redirect{{SourcePath: "/old/", Target: "/old", Status: 301}})
	hops, loop := table.Follow("/old/")
	if !loop || len(hops) != 2 || !hops[1].Slash {
		t.Fatalf("Follow(/old/) = %+v, loop %v; want /old/ -> /old -> /old/ reported as a loop", hops, loop)
	}
	if hops, loop := table.Follow("/robots.txt"); loop || len(hops) != 0 {
		t.Fatalf("Follow(/robots.txt) = %+v, %v; want no hops for a file name", hops, loop)
	}
	var v ValidationError
	if err := checkLoop(nil, uuid.Nil, Input{SourcePath: "/old/", Target: "/old", Status: 301}); !errors.As(err, &v) {
		t.Fatalf("checkLoop(/old/ -> /old) = %v, want a loop", err)
	}
	if err := checkLoop(nil, uuid.Nil, Input{SourcePath: "/old/", Target: "/new", Status: 301}); err != nil {
		t.Fatalf("checkLoop(/old/ -> /new) = %v, want no loop", err)
	}
}

func TestHitCounterKeepsOldDaysForTheArchive(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 301)`, id, "/archive-hits-"+token()+"/"); err != nil {
		t.Fatalf("insert redirect: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirect_hit_days (redirect_id, day, hits) VALUES ($1, current_date - 30, 100)`, id); err != nil {
		t.Fatalf("seed old hits: %v", err)
	}
	if err := NewHitCounter(pool).KeepDaysForArchive().Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var days int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM redirect_hit_days WHERE redirect_id = $1`, id).Scan(&days); err != nil || days != 1 {
		t.Fatalf("hit day rows = %d, %v; want the old row kept for archiving", days, err)
	}
}
