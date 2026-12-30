package purgeurls_test

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/purgeurls"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

const base = "https://www.example.com/"

type fixture struct {
	pool                     *pgxpool.Pool
	hello, about, hallo, old uuid.UUID
	start, news              uuid.UUID
	helloGroup               uuid.UUID
}

func setup(t *testing.T) fixture {
	t.Helper()
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	f := fixture{pool: pool, helloGroup: uuid.New()}
	insert := func(typ, slug, lang, status string, group uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, $2, $3, $4, $5, $6, $3, now())`, id, typ, slug, lang, group, status); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.hello = insert("post", "hello", "en", "published", f.helloGroup)
	f.hallo = insert("post", "hallo", "de", "published", f.helloGroup)
	f.about = insert("page", "about", "en", "published", uuid.New())
	f.old = insert("post", "draft-only", "en", "draft", uuid.New())
	f.start = insert("page", "start", "de", "published", uuid.New())
	for i := range 10 {
		insert("post", fmt.Sprintf("post-%d", i), "en", "published", uuid.New())
	}
	f.news = uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, 'category', 'en', 'news', 'News', $1)`, f.news); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, f.hello, f.news); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('de', $1)`, f.start); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, entry_id) VALUES ($1, '/blog/hi/', '/blog/hello/', 301, $2)`, uuid.New(), f.hello); err != nil {
		t.Fatal(err)
	}
	return f
}

func expand(t *testing.T, f fixture, tags ...string) []string {
	t.Helper()
	return expandMedia(t, f, nil, tags...)
}

func expandMedia(t *testing.T, f fixture, mediaURL func(string) string, tags ...string) []string {
	t.Helper()
	urls, err := purgeurls.Expand(t.Context(), f.pool, base, mediaURL, tags)
	if err != nil {
		t.Fatalf("Expand(%v): %v", tags, err)
	}
	paths := make([]string, len(urls))
	for i, u := range urls {
		p, ok := strings.CutPrefix(u, "https://www.example.com")
		if !ok {
			t.Fatalf("url %q is not under the base", u)
		}
		paths[i] = p
	}
	return paths
}

func checkPaths(t *testing.T, got, want, absent []string) {
	t.Helper()
	for _, p := range want {
		if !slices.Contains(got, p) {
			t.Errorf("missing %s in %v", p, got)
		}
	}
	for _, p := range absent {
		if slices.Contains(got, p) {
			t.Errorf("unexpected %s in %v", p, got)
		}
	}
}

// Moderation publishes only this tag, so a comment taken down must leave the
// CDN with the addresses an edit of its entry purges and the public API's list.
func TestCommentsTagGivesTheEntryAddressesAndTheAPIList(t *testing.T) {
	f := setup(t)
	entry := expand(t, f, "entry:"+f.hello.String())
	if len(entry) == 0 {
		t.Fatal("the entry tag gives no address")
	}
	want := append([]string{"/api/public/v1/comments/" + f.hello.String()}, entry...)
	if got := expand(t, f, "comments:"+f.hello.String()); !slices.Equal(got, want) {
		t.Fatalf("comments tag = %v, want %v", got, want)
	}
}

func TestExpandEntryAndGroupTags(t *testing.T) {
	f := setup(t)
	got := expand(t, f, "entry:"+f.hello.String(), "group:"+f.helloGroup.String(), "entry:"+f.start.String())
	checkPaths(t, got,
		[]string{"/blog/hello/", "/blog/hello.md", "/de/blog/hallo/", "/de/blog/hallo.md", "/blog/hi/", "/de/", "/de/start/"},
		[]string{"/about/", "/blog/", "/de/blog/hello/", "/sitemap-en.xml"})
}

func TestExpandListTag(t *testing.T) {
	f := setup(t)
	got := expand(t, f, "list:post:en")
	checkPaths(t, got,
		[]string{"/", "/blog/", "/blog/page/2/", "/blog/page/3/", "/rss-en.xml", "/sitemap-en.xml", "/sitemap-de.xml", "/llms.txt", "/AGENTS.md", "/category/news/"},
		[]string{"/blog/page/4/", "/blog/hello/", "/about/", "/de/", "/de/blog/", "/robots.txt"})
}

func TestExpandPostListTagPurgesOnlyFallbackRoots(t *testing.T) {
	f := setup(t)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'page', 'home', 'en', $2, 'published', 'Home', now())`, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	checkPaths(t, expand(t, f, "list:post:en"), []string{"/blog/"}, []string{"/"})

	if _, err := f.pool.Exec(t.Context(), `DELETE FROM site_language_settings WHERE lang = 'de'`); err != nil {
		t.Fatal(err)
	}
	checkPaths(t, expand(t, f, "list:post:de"), []string{"/de/", "/de/blog/"}, nil)
}

func TestExpandPageListTagLeavesTermArchives(t *testing.T) {
	checkPaths(t, expand(t, setup(t), "list:page:en"), []string{"/sitemap-en.xml", "/llms.txt"}, []string{"/category/news/", "/blog/"})
}

func TestExpandListTagPurgesPageAShrunkArchiveLost(t *testing.T) {
	f := setup(t)
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET status = 'draft' WHERE id = $1`, f.hello); err != nil {
		t.Fatal(err)
	}
	checkPaths(t, expand(t, f, "list:post:en"), []string{"/blog/", "/blog/page/2/"}, []string{"/blog/page/3/"})
}

func TestExpandTermAndLangTags(t *testing.T) {
	f := setup(t)
	checkPaths(t, expand(t, f, "term:"+f.news.String()),
		[]string{"/category/news/", "/sitemap-en.xml", "/blog/hello/", "/blog/hello.md"},
		[]string{"/blog/", "/blog/post-1/", "/de/blog/hallo/"})
	checkPaths(t, expand(t, f, "lang:de"),
		[]string{"/de/", "/de/blog/", "/de/blog/hallo/", "/de/start/", "/rss-de.xml"},
		[]string{"/about/", "/blog/hello/"})
}

func TestExpandListsTaggedPagesBeforeBroadFill(t *testing.T) {
	f := setup(t)
	got := expand(t, f, "site", "lang:en", "list:post:en", "term:"+f.news.String(), "entry:"+f.about.String())
	tagged := []string{"/about/", "/about.md", "/blog/hello/", "/category/news/"}
	broad := []string{"/sitemap-en.xml", "/blog/", "/", "/robots.txt", "/blog/post-0/", "/de/blog/hallo/"}
	checkPaths(t, got, append(tagged, broad...), nil)
	last := -1
	for _, p := range tagged {
		last = max(last, slices.Index(got, p))
	}
	for _, p := range broad {
		if i := slices.Index(got, p); i < last {
			t.Errorf("%s at %d comes before the tagged pages end at %d: %v", p, i, last, got)
		}
	}
}

func TestExpandSiteListsEveryPage(t *testing.T) {
	f := setup(t)
	got := expand(t, f, "site")
	checkPaths(t, got,
		[]string{"/", "/robots.txt", "/sitemap-index.xml", "/.well-known/tdmrep.json", "/about/", "/blog/hello/", "/blog/page/2/", "/de/blog/hallo/", "/category/news/", "/llms-full.txt"},
		[]string{"/draft-only/", "/blog/draft-only/"})
	if n := len(slices.Compact(slices.Sorted(slices.Values(got)))); n != len(got) {
		t.Fatalf("site expansion has duplicates: %v", got)
	}
}

func TestExpandSiteListsTheSitemapOfASwitchedOffLanguage(t *testing.T) {
	f := setup(t)
	if _, err := f.pool.Exec(t.Context(), `UPDATE languages SET active = false WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	checkPaths(t, expand(t, f, "site"), []string{"/sitemap-de.xml", "/sitemap-en.xml", "/sitemap-index.xml"}, nil)
}

func TestExpandBorrowedAddressesWithFallback(t *testing.T) {
	f := setup(t)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, post_language_fallback) VALUES (true, 'default')`); err != nil {
		t.Fatal(err)
	}
	checkPaths(t, expand(t, f, "entry:"+f.hello.String()), []string{"/blog/hello/", "/de/blog/hello/"}, nil)
	checkPaths(t, expand(t, f, "lang:de"), []string{"/de/blog/post-1/"}, []string{"/de/about/"})
	checkPaths(t, expand(t, f, "list:post:en"), []string{"/de/blog/", "/de/blog/page/2/"}, nil)
}

func TestExpandPathTagsGiveBothAddresses(t *testing.T) {
	f := setup(t)
	got := expand(t, f, "path:/about", "path:/")
	checkPaths(t, got, []string{"/about", "/about/", "/"}, []string{"//", "/blog/"})
}

func TestExpandPathTagsGiveMarkdownMirrorsAndInversePages(t *testing.T) {
	f := setup(t)
	checkPaths(t, expand(t, f, "path:/blog/hello"),
		[]string{"/blog/hello", "/blog/hello/", "/blog/hello.md"}, nil)
	checkPaths(t, expand(t, f, "path:/blog/hello.md"),
		[]string{"/blog/hello.md", "/blog/hello/"}, []string{"/blog/hello.md/"})
	checkPaths(t, expand(t, f, "path:/"), []string{"/", "/index.md"}, nil)
}

func TestExpandSkipsTagsWithoutURLs(t *testing.T) {
	f := setup(t)
	if got := expand(t, f, "public-api", "every-publish", "redirects", "media:"+uuid.NewString(), "entry:not-a-uuid"); len(got) != 0 {
		t.Fatalf("Expand = %v, want no URLs", got)
	}
}

func TestExpandMediaTagsGiveFileAndResizedImageURLs(t *testing.T) {
	f := setup(t)
	live, gone := uuid.New(), uuid.New()
	liveKey := "2026/12/" + live.String() + ".png"
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,status) VALUES ($1,$2,'a.png','image/png',1,'','x','live')`, live, liveKey); err != nil {
		t.Fatal(err)
	}
	goneKey := "2026/11/" + uuid.NewString() + "/" + gone.String() + ".jpg"
	got := expand(t, f, "media:"+live.String(), "media:"+gone.String(), "media-file:"+goneKey, "entry:"+f.about.String())
	for _, key := range []string{liveKey, goneKey} {
		href := strings.ReplaceAll("/media/"+key, "/", "%2F")
		want := []string{"/media/" + key}
		for _, w := range []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"} {
			want = append(want, "/_image/?href="+href+"&w="+w+"&q=85&f=webp")
		}
		for _, w := range []string{"32", "180"} {
			want = append(want, "/_image/?href="+href+"&w="+w+"&q=85&f=png")
		}
		checkPaths(t, got, want, nil)
	}
	if n := len(got); n != 2*11+2 {
		t.Fatalf("Expand gave %d URLs, want 2 files with 10 copies each and the entry page with its mirror: %v", n, got)
	}
}

func TestExpandMediaTagsGivePublicMediaURLs(t *testing.T) {
	f := setup(t)
	id := uuid.New()
	key := "2026/12/" + id.String() + ".png"
	images := func(href string) []string {
		var paths []string
		for _, w := range []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"} {
			paths = append(paths, "/_image/?href="+url.QueryEscape(href)+"&w="+w+"&q=85&f=webp")
		}
		for _, w := range []string{"32", "180"} {
			paths = append(paths, "/_image/?href="+url.QueryEscape(href)+"&w="+w+"&q=85&f=png")
		}
		return paths
	}
	for _, tc := range []struct {
		name, publicURL string
		object          bool
	}{
		{"own host", "https://www.example.com/files", true},
		{"other host", "https://media.example.net/bucket", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaURL := func(k string) string { return storage.PublicObjectURL(tc.publicURL, "site", k) }
			public := tc.publicURL + "/site/" + key
			got := expandMedia(t, f, mediaURL, "media-file:"+key)
			want := append([]string{"/media/" + key}, images("/media/"+key)...)
			want = append(want, images(public)...)
			objectPath := strings.TrimPrefix(public, "https://www.example.com")
			if tc.object {
				want = append(want, objectPath)
			}
			checkPaths(t, got, want, nil)
			if len(got) != len(want) {
				t.Fatalf("Expand gave %d URLs, want %d: %v", len(got), len(want), got)
			}
		})
	}
}

func TestExpandMediaTagsGiveVersionedImageURLs(t *testing.T) {
	f := setup(t)
	live := uuid.New()
	liveKey := "2026/12/" + live.String() + ".png"
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,status) VALUES ($1,$2,'a.png','image/png',1,'','89abcdef0123','live')`, live, liveKey); err != nil {
		t.Fatal(err)
	}
	goneKey := "2026/11/" + uuid.NewString() + ".jpg"
	got := expand(t, f, "media:"+live.String(), "media-file:"+goneKey, "media-file-version:0123abcd:"+goneKey, "media-file-version:bogus:"+goneKey)
	for key, version := range map[string]string{liveKey: "89abcdef", goneKey: "0123abcd"} {
		href := strings.ReplaceAll("/media/"+key, "/", "%2F")
		var want []string
		for _, w := range []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"} {
			want = append(want, "/_image/?href="+href+"&w="+w+"&q=85&f=webp&v="+version)
		}
		for _, w := range []string{"32", "180"} {
			want = append(want, "/_image/?href="+href+"&w="+w+"&q=85&f=png&v="+version)
		}
		checkPaths(t, got, want, nil)
	}
	if n := len(got); n != 2*21 {
		t.Fatalf("Expand gave %d URLs, want 2 files with a file and 20 copies each: %v", n, got)
	}
}

func TestExpandEmitsTheEncodedSpellingOfUnicodeAddresses(t *testing.T) {
	f := setup(t)
	id := uuid.New()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'post', 'معلومات-الزوار', 'en', $1, 'published', 'Arabic', now())`, id); err != nil {
		t.Fatal(err)
	}
	got := expand(t, f, "entry:"+id.String())
	encoded := "/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/"
	checkPaths(t, got,
		[]string{encoded, "/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1.md"},
		[]string{"/blog/معلومات-الزوار/"})
}
