package content

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

// The store has no pool, so a query that still ran would panic.
func TestReadsWithinRunsNoQueryPastTheLimit(t *testing.T) {
	read := (&Store{}).readsWithin(t.Context(), 0)
	if err := read(func(pgx.Rows, error) error { return nil }, `SELECT 1`); !errors.Is(err, db.ErrTimeout) {
		t.Errorf("got %v, want %v", err, db.ErrTimeout)
	}
}

// RandomPaths returns n paths, the same ones every time. Many are other ways to
// write /blog/target/, and the rest come close.
func RandomPaths(n int) []string {
	random := rand.New(rand.NewPCG(1, 2))
	pick := func(parts ...string) string { return parts[random.IntN(len(parts))] }
	odd := func() string {
		var b strings.Builder
		for range random.IntN(3) {
			b.WriteString(pick("x", "x", "..", "..", "%2e.", ".%2E", ".", ".%09.", "..%0a", "%0D..", "%09", "%0A", "",
				"%2F..", "..%5c", "%2f", "x%2Fy", "50%", "%2", "%FF", "%2561", "%25", "%3F", "ש"))
			b.WriteString(pick("/", "/", "/", "/", "//", `\`, "%2F", "%5C", "/%09/"))
		}
		return b.String()
	}
	paths := make([]string, 0, n)
	for len(paths) < n {
		path := "/" + odd() + pick("blog", "blog", "%62log", "blog%09") + pick("/", "/", "//", "%2f") + odd() +
			pick("target", "target", "targe%74", "tar%0Dget") + pick("/", "/", "/", "//", "") + odd()
		// Two slashes at the start are another host.
		if !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, `/\`) {
			paths = append(paths, path)
		}
	}
	return paths
}

// A key says where its address leads, whichever way the address is written.
func TestLinkKeysLeadWhereTheirAddressesDo(t *testing.T) {
	pool := testdb.Open(t)
	site := newLinkSite("https://site.test")
	paths := RandomPaths(20000)
	// A path that is escaped twice has no page, however its slashes are written.
	page := func(path string) string {
		if path = linkPath(path); redirects.EscapedTwice(path) {
			return "no page"
		}
		return path
	}
	for _, start := range []string{"", "https://site.test", "HTTP://SITE.test/"} {
		rows, err := pool.Query(t.Context(), `SELECT COALESCE(entry_link_key($2 || path), '') FROM unnest($1::text[]) WITH ORDINALITY AS p (path, n) ORDER BY n`, paths, start)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		wrong := 0
		for i, path := range paths {
			sitePath, ok := site.path(keys[i])
			if got, want := page(sitePath), page(strings.ReplaceAll(path, `\`, "/")); !ok || got != want {
				if wrong++; wrong <= 5 {
					t.Errorf("%s%s has the key %s, which leads to %q, want %q", start, path, keys[i], got, want)
				}
			}
		}
		if wrong > 5 {
			t.Errorf("%d of %d keys of %q addresses lead to another page", wrong, len(paths), start)
		}
	}
}
