package languages

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func insertPublished(t *testing.T, pool *pgxpool.Pool, typ, lang, slug string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		VALUES (gen_random_uuid(), $1, $2, $3, gen_random_uuid(), 'Entry', 'published', now())`, typ, slug, lang); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
}

// redirectTargets returns the target of the redirect at each path, or "" when
// there is none.
func redirectTargets(t *testing.T, pool *pgxpool.Pool, paths ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, path := range paths {
		var target string
		err := pool.QueryRow(t.Context(), `SELECT target FROM redirects WHERE source_path = $1`, path).Scan(&target)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		got[path] = target
	}
	return got
}

func wantTargets(t *testing.T, pool *pgxpool.Pool, want map[string]string) {
	t.Helper()
	paths := []string{}
	for path := range want {
		paths = append(paths, path)
	}
	got := redirectTargets(t, pool, paths...)
	for path, target := range want {
		if got[path] != target {
			t.Errorf("redirect at %s = %q, want %q", path, got[path], target)
		}
	}
}

func TestPrefixChangeRedirectsOldAddresses(t *testing.T) {
	s, pool, _ := newStore(t)
	ctx := t.Context()
	if _, err := s.Create(ctx, Input{Code: "de", Name: "Deutsch"}); err != nil {
		t.Fatal(err)
	}
	insertPublished(t, pool, "page", "de", "about")
	insertPublished(t, pool, "post", "de", "hello")
	insertPage(t, pool, "de", "unpublished")
	if _, err := pool.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES (gen_random_uuid(), 'category', 'de', 'news', 'News', gen_random_uuid())`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// RemoveLanguages cannot delete a language its terms still use.
		if _, err := pool.Exec(context.Background(), `DELETE FROM terms WHERE lang = 'de'`); err != nil {
			t.Errorf("remove test terms: %v", err)
		}
	})

	if _, err := s.Update(ctx, "de", Update{URLPrefix: ptr("deu")}); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, pool, map[string]string{
		"/de/":               "/deu/",
		"/de/blog/":          "/deu/blog/",
		"/de/about/":         "/deu/about/",
		"/de/blog/hello/":    "/deu/blog/hello/",
		"/de/category/news/": "/deu/category/news/",
		"/de/unpublished/":   "",
	})

	// Going back must not leave /de/about/ redirecting to /deu/about/ and back.
	if _, err := s.Update(ctx, "de", Update{URLPrefix: ptr("de")}); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, pool, map[string]string{
		"/de/about/":  "",
		"/deu/about/": "/de/about/",
		"/de/":        "",
		"/deu/":       "/de/",
	})
}

func TestDefaultMoveRedirectsAddressesNoLongerServed(t *testing.T) {
	s, pool, _ := newStore(t)
	ctx := t.Context()
	if _, err := s.Create(ctx, Input{Code: "fr", Name: "Français"}); err != nil {
		t.Fatal(err)
	}
	insertPublished(t, pool, "page", "en", "contact")
	insertPublished(t, pool, "page", "en", "about")
	insertPublished(t, pool, "page", "fr", "about")
	if _, err := s.Update(ctx, "fr", Update{IsDefault: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, pool, map[string]string{
		"/contact/":  "/en/contact/",
		"/fr/about/": "/about/",
		"/fr/":       "/",
		"/fr/blog/":  "/blog/",
		"/about/":    "",
		"/":          "",
		"/blog/":     "",
		"/en/about/": "",
	})
}
