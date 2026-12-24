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
	// Eleven posts in news fill two pages of the blog index and of its archive.
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		SELECT gen_random_uuid(), 'post', 'post-' || n, 'de', gen_random_uuid(), 'Post', 'published', now()
		FROM generate_series(1, 10) n`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `WITH term AS (
			INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
			VALUES (gen_random_uuid(), 'category', 'de', 'news', 'News', gen_random_uuid()) RETURNING id)
		INSERT INTO entry_terms (entry_id, term_id)
		SELECT e.id, term.id FROM entries e, term WHERE e.lang = 'de' AND e.type = 'post'`); err != nil {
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
		"/de/blog/hello.md":  "/deu/blog/hello.md",
		"/de/about.md":       "/deu/about.md",
		"/de.md":             "/deu.md",
		"/de/category/news/": "/deu/category/news/",
		"/de/unpublished/":   "",

		"/de/blog/page/1/":          "/deu/blog/",
		"/de/blog/page/2/":          "/deu/blog/page/2/",
		"/de/blog/page/3/":          "",
		"/de/category/news/page/1/": "/deu/category/news/",
		"/de/category/news/page/2/": "/deu/category/news/page/2/",
		"/de/category/news/page/3/": "",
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

	// Another language taking over the vacated /deu/ prefix serves it, so the
	// redirects the move left there go.
	if _, err := s.Create(ctx, Input{Code: "nl", Name: "Nederlands", URLPrefix: ptr("deu")}); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, pool, map[string]string{
		"/deu/":               "",
		"/deu/about/":         "",
		"/deu.md":             "",
		"/deu/about.md":       "",
		"/deu/blog/page/2/":   "",
		"/deu/category/news/": "",
		"/de/about/":          "",
	})
}

func setPostFallback(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, post_language_fallback) VALUES (true, 'default')
		ON CONFLICT (id) DO UPDATE SET post_language_fallback = 'default'`); err != nil {
		t.Fatal(err)
	}
}

func insertPosts(t *testing.T, pool *pgxpool.Pool, lang string, n int) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		SELECT gen_random_uuid(), 'post', 'post-' || n, $1, gen_random_uuid(), 'Post', 'published', now()
		FROM generate_series(1, $2::int) n`, lang, n); err != nil {
		t.Fatal(err)
	}
}

// translatePost gives an English post a German version with the given status.
func translatePost(t *testing.T, pool *pgxpool.Pool, slug, status string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		SELECT gen_random_uuid(), 'post', slug, 'de', translation_group, 'Beitrag', $2, now()
		FROM entries WHERE lang = 'en' AND type = 'post' AND slug = $1`, slug, status); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixChangeRedirectsListPagesOfBorrowedPosts(t *testing.T) {
	for _, tt := range []struct {
		name     string
		fallback bool
		english  int
		setup    func(t *testing.T, pool *pgxpool.Pool)
		want     map[string]string
	}{
		{
			name: "every post borrowed", fallback: true, english: 11,
			want: map[string]string{"/de/blog/page/2/": "/deu/blog/page/2/", "/de/blog/page/3/": ""},
		},
		{
			name: "a translated post counts once", fallback: true, english: 10,
			setup: func(t *testing.T, pool *pgxpool.Pool) { translatePost(t, pool, "post-1", "published") },
			want:  map[string]string{"/de/blog/page/1/": "/deu/blog/", "/de/blog/page/2/": ""},
		},
		{
			name: "a post with a draft translation is still borrowed", fallback: true, english: 11,
			setup: func(t *testing.T, pool *pgxpool.Pool) { translatePost(t, pool, "post-1", "draft") },
			want:  map[string]string{"/de/blog/page/2/": "/deu/blog/page/2/"},
		},
		{
			name: "own and borrowed posts together", fallback: true, english: 6,
			setup: func(t *testing.T, pool *pgxpool.Pool) { insertPosts(t, pool, "de", 5) },
			want:  map[string]string{"/de/blog/page/2/": "/deu/blog/page/2/", "/de/blog/page/3/": ""},
		},
		{
			name: "fallback off", english: 11,
			want: map[string]string{"/de/blog/": "/deu/blog/", "/de/blog/page/2/": ""},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, pool, _ := newStore(t)
			if _, err := s.Create(t.Context(), Input{Code: "de", Name: "Deutsch"}); err != nil {
				t.Fatal(err)
			}
			if tt.fallback {
				setPostFallback(t, pool)
			}
			insertPosts(t, pool, "en", tt.english)
			if tt.setup != nil {
				tt.setup(t, pool)
			}
			if _, err := s.Update(t.Context(), "de", Update{URLPrefix: ptr("deu")}); err != nil {
				t.Fatal(err)
			}
			wantTargets(t, pool, tt.want)
		})
	}
}

func TestDefaultMoveCountsListPagesOfTheNewDefault(t *testing.T) {
	s, pool, _ := newStore(t)
	if _, err := s.Create(t.Context(), Input{Code: "de", Name: "Deutsch"}); err != nil {
		t.Fatal(err)
	}
	setPostFallback(t, pool)
	insertPosts(t, pool, "en", 11)
	insertPosts(t, pool, "de", 1)
	if _, err := s.Update(t.Context(), "de", Update{IsDefault: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	// The default language borrows nothing, so /blog/page/2/ no longer exists.
	wantTargets(t, pool, map[string]string{"/de/blog/": "/blog/", "/de/blog/page/2/": ""})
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
		"/contact/":    "/en/contact/",
		"/fr/about/":   "/about/",
		"/fr/about.md": "/about.md",
		"/fr.md":       "/index.md",
		"/contact.md":  "/en/contact.md",
		"/about.md":    "",
		"/index.md":    "",
		"/fr/":         "/",
		"/fr/blog/":    "/blog/",
		"/about/":      "",
		"/":            "",
		"/blog/":       "",
		"/en/about/":   "",
	})
}

func TestDefaultMoveReplacesRedirectAtHandedOverAddress(t *testing.T) {
	s, pool, _ := newStore(t)
	ctx := t.Context()
	if _, err := s.Create(ctx, Input{Code: "fr", Name: "Français"}); err != nil {
		t.Fatal(err)
	}
	insertPublished(t, pool, "page", "en", "about")
	insertPublished(t, pool, "page", "fr", "about")
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status)
		VALUES (gen_random_uuid(), '/about/', '/fr/about/', 301)`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Update(ctx, "fr", Update{IsDefault: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	// French now serves /about/; keeping the redirect there would bounce
	// visitors between /about/ and /fr/about/.
	wantTargets(t, pool, map[string]string{
		"/about/":    "",
		"/fr/about/": "/about/",
	})
}
