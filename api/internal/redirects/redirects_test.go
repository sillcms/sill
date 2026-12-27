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
	"gocms/api/internal/testdb"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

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
		{"home in a language left out", EntryRef{Type: "page", Slug: "home", Lang: "fr"}, ""},
		{"page in a language left out", EntryRef{Type: "page", Slug: "about", Lang: "fr"}, ""},
		{"homepage in a language left out", EntryRef{Type: "post", Slug: "salut", Lang: "fr", Homepage: true}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EntryPath(tt.entry, langs); got != tt.want {
				t.Fatalf("EntryPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestListAndTermPathsNeedTheirLanguage(t *testing.T) {
	for _, tc := range []struct{ lang, list, term, blog, home string }{
		{"en", "/blog/", "/tag/go/", "/blog/", "/"},
		{"de", "/de/blog/", "/de/tag/go/", "/de/blog/", "/de/"},
		{"fr", "", "", "", ""},
	} {
		for name, got := range map[string][2]string{
			"EntryListPath": {EntryListPath("post", tc.lang, twoLanguages), tc.list},
			"TermPath":      {TermPath(TermRef{Taxonomy: "tag", Slug: "go", Lang: tc.lang}, twoLanguages), tc.term},
			"BlogPath":      {BlogPath(tc.lang, twoLanguages), tc.blog},
			"HomePath":      {HomePath(tc.lang, twoLanguages), tc.home},
		} {
			if got[0] != got[1] {
				t.Errorf("%s in %s = %q, want %q", name, tc.lang, got[0], got[1])
			}
		}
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
		{"phone target", Input{SourcePath: "/old/", Target: "tel:+15550100", Status: 301}, false},
		{"mail target", Input{SourcePath: "/old/", Target: "mailto:ann@example.com", Status: 301}, false},
		{"schemeless URL target", Input{SourcePath: "/old/", Target: "//example.com/new", Status: 301}, false},
		{"hostless URL target", Input{SourcePath: "/old/", Target: "https://", Status: 301}, false},
		{"target with space", Input{SourcePath: "/old/", Target: "/new path/", Status: 301}, false},
		{"bad status", Input{SourcePath: "/old/", Target: "/new/", Status: 308}, false},
		{"catch-all pattern source", Input{SourcePath: "/*", Target: "/", Status: 301}, false},
		{"exact self redirect", Input{SourcePath: "/old/", Target: "/old/", Status: 301}, false},
		{"exact self redirect with query", Input{SourcePath: "/old/", Target: "/old/?x=1", Status: 301}, false},
		{"pattern target matched by source", Input{SourcePath: "/blog/*", Target: "/blog/x", Status: 301}, false},
		{"identity splat target", Input{SourcePath: "/blog/*", Target: "/blog/:splat", Status: 301}, false},
		{"pattern source", Input{SourcePath: "/old/*", Target: "/new/:splat", Status: 301}, true},
		{"pattern target without splat", Input{SourcePath: "/old/*", Target: "/new/", Status: 301}, true},
		{"splat target on exact source", Input{SourcePath: "/old/", Target: "/new/:splat", Status: 301}, false},
		{"splat target in query", Input{SourcePath: "/old/*", Target: "/new/?x=:splat", Status: 301}, false},
		{"splat target in host", Input{SourcePath: "/old/*", Target: "https://:splat.example.com/", Status: 301}, false},
		{"embedded wildcard source", Input{SourcePath: "/old/*/x", Target: "/", Status: 301}, false},
		{"placeholder source", Input{SourcePath: "/blog/:slug", Target: "/", Status: 301}, true},
		{"placeholder target", Input{SourcePath: "/blog/:year/:slug/", Target: "/posts/:slug/", Status: 301}, true},
		{"placeholder and splat", Input{SourcePath: "/:lang/docs/*", Target: "https://docs.example.com/:lang/:splat", Status: 302}, true},
		{"placeholder starting with a digit", Input{SourcePath: "/blog/:1st", Target: "/", Status: 301}, false},
		{"empty placeholder", Input{SourcePath: "/blog/:", Target: "/", Status: 301}, false},
		{"repeated placeholder", Input{SourcePath: "/:a/:a", Target: "/", Status: 301}, false},
		{"placeholder named splat", Input{SourcePath: "/blog/:splat", Target: "/", Status: 301}, false},
		{"placeholder target in query", Input{SourcePath: "/blog/:slug", Target: "/posts/?q=:slug", Status: 301}, false},
		{"placeholder target in host", Input{SourcePath: "/blog/:slug", Target: "https://:slug.example.com/", Status: 301}, false},
		{"splat target without splat source", Input{SourcePath: "/blog/:slug", Target: "/posts/:splat", Status: 301}, false},
		{"placeholder target matched by source", Input{SourcePath: "/blog/:slug", Target: "/blog/x", Status: 301}, false},
		{"identity placeholder target", Input{SourcePath: "/blog/:slug", Target: "/blog/:slug", Status: 301}, false},
		{"force-flag source", Input{SourcePath: "/old!", Target: "/", Status: 301}, false},
		{"colon inside a segment", Input{SourcePath: "/wiki/Special:Random", Target: "/", Status: 301}, true},
		{"bang inside a path", Input{SourcePath: "/hey!/there", Target: "/", Status: 301}, true},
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

func TestCreateExactTxRejectsPatternSource(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, written, err := store.CreateExactTx(t.Context(), tx, Input{SourcePath: "/old-" + token() + "/*", Target: "/new/", Status: 301})
		if err == nil {
			return errors.New("CreateExactTx accepted a pattern source")
		}
		if written {
			return errors.New("CreateExactTx wrote a pattern source")
		}
		var validation ValidationError
		if !errors.As(err, &validation) || validation.Field != "source_path" {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("CreateExactTx with a pattern source: %v", err)
	}
}

func TestInputValidationSelfRedirectNamesTarget(t *testing.T) {
	err := (Input{SourcePath: "/*", Target: "/", Status: 301}).validate()
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("validate() error = %v, want ValidationError", err)
	}
	if validation.Field != "target" {
		t.Fatalf("validation field = %q, want target", validation.Field)
	}
}

func TestValidateNotFoundPath(t *testing.T) {
	tests := []struct {
		path string
		ok   bool
	}{
		{"/", true},
		{"/missing?x=1", true},
		{"/" + strings.Repeat("a", 199), true},
		{"missing", false},
		{"/" + strings.Repeat("a", 200), false},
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

func TestShouldRecordNotFoundFiltersScannerProbes(t *testing.T) {
	probes := []string{
		"/wp-admin", "/wp-admin/setup-config.php", "/WP-CONTENT/plugins/x", "/wp-includes/js/x",
		"/.env", "/.git/config", "/admin/.git/config", "/blog/.env", "/probe.php", "/probe.env", "/probe.asp", "/probe.aspx",
		"/probe.cgi", "/probe.sql", "/probe.bak", "/probe.git", "/PROBE.PHP?x=1",
	}
	for _, path := range probes {
		if ShouldRecordNotFound(path) {
			t.Errorf("ShouldRecordNotFound(%q) = true, want scanner probe filtered", path)
		}
	}
	for _, path := range []string{"/", "/missing/", "/blog/missing/", "/wp-administrivia/", "/file.html"} {
		if !ShouldRecordNotFound(path) {
			t.Errorf("ShouldRecordNotFound(%q) = false, want real 404 recorded", path)
		}
	}
}

func TestStoreCreateUpdateDeleteAndNotify(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	source := "/old-" + token() + "/"
	target := "/new-" + token() + "/"

	saved, err := store.Create(context.Background(), Input{SourcePath: source, Target: target, Status: 301}, nil)
	r := saved.Redirect
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if r.ID == uuid.Nil || r.SourcePath != source || r.Target != target || r.Status != 301 {
		t.Fatalf("unexpected redirect: %+v", r)
	}
	if len(notify.Calls()) != 1 {
		t.Fatalf("notifier calls after create = %d, want 1", len(notify.Calls()))
	}
	if len(notify.Calls()) != 1 || len(notify.Calls()[0]) != 1 || notify.Calls()[0][0] != "redirects" {
		t.Fatalf("redirect create tags = %#v, want exactly redirects", notify.Calls())
	}
	if _, err := store.Create(context.Background(), Input{SourcePath: source, Target: "/elsewhere/", Status: 301}, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create error = %v, want ErrConflict", err)
	}

	saved, err = store.Update(context.Background(), r.ID, Input{SourcePath: source, Target: "https://example.com/new", Status: 302})
	updated := saved.Redirect
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Target != "https://example.com/new" || updated.Status != 302 {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if len(notify.Calls()) != 2 {
		t.Fatalf("notifier calls after update = %d, want 2", len(notify.Calls()))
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

	if _, err := store.Delete(context.Background(), r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(notify.Calls()) != 3 {
		t.Fatalf("notifier calls after delete = %d, want 3", len(notify.Calls()))
	}
	if _, err := store.Get(context.Background(), r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete error = %v, want not found", err)
	}
}

// Two sources that differ only in how characters are encoded are one address.
func TestStoreRefusesASourceTakenInAnotherSpelling(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	ctx, base := t.Context(), "/"+token()
	letters, small, encoded := base+"/ש/", base+"/%d7%a9/", base+"/%D7%A9/"
	saved, err := store.Create(ctx, Input{SourcePath: letters, Target: "/new/", Status: 301}, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	other, err := store.Create(ctx, Input{SourcePath: base + "/other/", Target: "/new/", Status: 301}, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for _, source := range []string{letters, small, encoded} {
		in := Input{SourcePath: source, Target: "/elsewhere/", Status: 301}
		if _, err := store.Create(ctx, in, nil); !errors.Is(err, ErrConflict) {
			t.Errorf("create %s beside %s: err = %v, want ErrConflict", source, letters, err)
		}
		if _, err := store.Update(ctx, other.Redirect.ID, in); !errors.Is(err, ErrConflict) {
			t.Errorf("update to %s beside %s: err = %v, want ErrConflict", source, letters, err)
		}
		importExact := func(in Input) (r Redirect, written bool, err error) {
			err = pgx.BeginFunc(ctx, store.pool, func(tx pgx.Tx) error {
				r, written, err = store.CreateExactTx(ctx, tx, in)
				return err
			})
			return r, written, err
		}
		if _, _, err := importExact(in); !errors.Is(err, ErrConflict) {
			t.Errorf("import %s beside %s: err = %v, want ErrConflict", source, letters, err)
		}
		in.Target = "/new/"
		if r, written, err := importExact(in); err != nil || written || r.ID != saved.Redirect.ID {
			t.Errorf("import %s with the same target = %s written %v, %v; want the existing rule", source, r.SourcePath, written, err)
		}
	}
	rows, err := store.Import(ctx, []Input{
		{SourcePath: encoded, Target: "/csv/", Status: 301},
		{SourcePath: base + "/é/", Target: "/csv/", Status: 301},
		{SourcePath: base + "/%c3%a9/", Target: "/csv/", Status: 301},
	}, nil, true)
	if err != nil || rows[0].Result != RowExists || rows[1].Result != RowReady || rows[2].Result != RowExists {
		t.Errorf("CSV rows = %+v, %v; want exists, ready, exists", rows, err)
	}
	if _, err := store.Update(ctx, saved.Redirect.ID, Input{SourcePath: encoded, Target: "/new/", Status: 301}); err != nil {
		t.Errorf("update a rule to another spelling of its own source: %v", err)
	}
	res, err := store.Test(ctx, TestInput{Path: encoded, Rule: &Input{SourcePath: letters, Target: "/candidate/", Status: 301}})
	if err != nil || res.Target != "/candidate/" {
		t.Errorf("test of a rule for %s at %s = %q, %v; want /candidate/", letters, encoded, res.Target, err)
	}

	// A pair saved while the two were different addresses still loads.
	if _, err := store.pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, only_when_missing)
		VALUES ($1, $2, '/import/', 301, true)`, uuid.New(), small); err != nil {
		t.Fatal(err)
	}
	list, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if r, _, ok := NewTable(list).Lookup(encoded); !ok || r.ID != saved.Redirect.ID {
		t.Errorf("the rule at %s = %+v, want the editor's", encoded, r)
	}
	if _, err := store.Update(ctx, saved.Redirect.ID, Input{SourcePath: encoded, Target: "/newer/", Status: 301}); !errors.Is(err, ErrConflict) {
		t.Errorf("update one rule of the pair: err = %v, want ErrConflict", err)
	}
}

func TestStoreGetBySourcePathMatchesPatterns(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	base := "/db-" + token()
	for _, in := range []Input{
		{SourcePath: base + "/exact/", Target: "/exact-wins/", Status: 301},
		{SourcePath: base + "/*", Target: "/new/:splat", Status: 301},
		{SourcePath: base + "/deep/*", Target: "/deep/:splat", Status: 302},
	} {
		if _, err := store.Create(context.Background(), in, nil); err != nil {
			t.Fatalf("create %s: %v", in.SourcePath, err)
		}
	}
	tests := []struct {
		path   string
		target string
		status int
	}{
		{base + "/exact/", "/exact-wins/", 301},
		{base + "/missing/", "/new/missing/", 301},
		{base + "/deep/missing/", "/deep/missing/", 302},
	}
	for _, tt := range tests {
		got, err := store.GetBySourcePath(context.Background(), tt.path)
		if err != nil || got.Target != tt.target || got.Status != tt.status {
			t.Errorf("GetBySourcePath(%q) = %+v, %v; want target %q status %d", tt.path, got, err, tt.target, tt.status)
		}
	}
}

func TestNotFoundLogUpsert(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	path := "/missing-" + token() + "/"

	first, err := store.RecordNotFound(context.Background(), NotFoundHit{Path: path})
	if err != nil {
		t.Fatalf("first hit: %v", err)
	}
	second, err := store.RecordNotFound(context.Background(), NotFoundHit{Path: path})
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
	list, err := store.ListNotFound(context.Background(), NotFoundFilter{Limit: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) == 0 || list[0].Path != topPath || list[0].Hits != maxHits+1 {
		t.Fatalf("top hit = %+v, want path %q with %d hits", list, topPath, maxHits+1)
	}
	if _, err := store.RecordNotFound(context.Background(), NotFoundHit{Path: "missing"}); err == nil {
		t.Fatal("invalid path accepted")
	}
}

func TestNotFoundScannerProbesAreNotRecorded(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	token := token()
	probes := []string{
		"/wp-admin/setup-config.php?u=" + token,
		"/.env?u=" + token,
		"/probe-" + token + ".php",
		"/probe-" + token + ".bak",
	}
	for _, path := range probes {
		nf, err := store.RecordNotFound(context.Background(), NotFoundHit{Path: path})
		if err != nil {
			t.Fatalf("RecordNotFound(%q): %v", path, err)
		}
		if nf.Hits != 0 {
			t.Fatalf("RecordNotFound(%q) hits = %d, want filtered zero-value hit", path, nf.Hits)
		}
		var count int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM not_found_log WHERE path = $1`, path).Scan(&count); err != nil {
			t.Fatalf("count probe %q: %v", path, err)
		}
		if count != 0 {
			t.Fatalf("scanner probe %q was recorded", path)
		}
	}
}

func TestNotFoundLogCap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM not_found_log`); err != nil {
		t.Fatalf("clear not-found log: %v", err)
	}
	seedToken := token()
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits, last_seen)
		SELECT '/bulk-'||$1||'-'||gs||'/', 1, now() + gs * interval '1 second'
		FROM generate_series(1, $2) gs`, seedToken, notFoundLogCap+50); err != nil {
		t.Fatalf("seed not-found log: %v", err)
	}
	zeroPath := "/bulk-zero-" + seedToken + "/"
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits, last_seen) VALUES ($1, 0, now() + interval '1 day')`, zeroPath); err != nil {
		t.Fatalf("seed zero-hit row: %v", err)
	}

	store := NewStore(pool, &testdb.Notifier{})
	hitPath := "/cap-hit-" + token() + "/"
	for i := 0; i < notFoundPruneEvery; i++ {
		if _, err := store.RecordNotFound(ctx, NotFoundHit{Path: hitPath}); err != nil {
			t.Fatalf("hit %d: %v", i+1, err)
		}
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM not_found_log`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != notFoundLogCap {
		t.Fatalf("not-found rows = %d, want cap %d", count, notFoundLogCap)
	}
	exists := func(path string) bool {
		t.Helper()
		var found bool
		if err := pool.QueryRow(ctx, `SELECT exists(SELECT 1 FROM not_found_log WHERE path = $1)`, path).Scan(&found); err != nil {
			t.Fatalf("check %s: %v", path, err)
		}
		return found
	}
	if exists(zeroPath) {
		t.Fatal("zero-hit row survived the cap although it had the fewest hits")
	}
	if exists("/bulk-" + seedToken + "-1/") {
		t.Fatal("oldest one-hit row survived the cap")
	}
	if !exists("/bulk-" + seedToken + "-52/") {
		t.Fatal("newer one-hit row was pruned before older rows")
	}
	if !exists(hitPath) {
		t.Fatal("high-hit row was pruned")
	}
}

func TestEntryMoveBackAndForthNeverLoops(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	a, b, c := "a-"+token(), "b-"+token(), "c-"+token()
	entryID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES ($1, 'page', $2, 'en', $1, 'Moving')`, entryID, "moving-"+token()); err != nil {
		t.Fatal(err)
	}
	move := func(from, to string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := RecordEntryMoveTx(ctx, tx, entryID, EntryRef{Type: "page", Slug: from, Lang: "en"}, EntryRef{Type: "page", Slug: to, Lang: "en"}, false); err != nil {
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
