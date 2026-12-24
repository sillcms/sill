package redirects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

type pathCase struct {
	Type     string `json:"type"`
	Slug     string `json:"slug"`
	Lang     string `json:"lang"`
	Homepage bool   `json:"homepage"`
	Taxonomy string `json:"taxonomy"`
	Base     string `json:"base"`
	Page     int    `json:"page"`
	Path     string `json:"path"`
	Mirror   string `json:"mirror"`
}

// TestSitePathsMatchWebCases reads the cases web/src/lib/site-paths.test.ts
// checks against the Astro path rules, so the two copies cannot drift apart.
func TestSitePathsMatchWebCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "test", "site-paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		PageSize  int `json:"page_size"`
		Languages []struct {
			Code      string `json:"code"`
			URLPrefix string `json:"url_prefix"`
			IsDefault bool   `json:"is_default"`
		} `json:"languages"`
		Taxonomies                                          []model.TaxonomyDef
		Entries, Terms, Homes, Blogs, Paged, Feeds, Mirrors []pathCase
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if cases.PageSize != ArchivePageSize {
		t.Errorf("ArchivePageSize = %d, web PAGE_SIZE case = %d", ArchivePageSize, cases.PageSize)
	}
	var langs []Language
	for _, l := range cases.Languages {
		langs = append(langs, Language{Code: l.Code, URLPrefix: l.URLPrefix, IsDefault: l.IsDefault})
	}
	check := func(kind string, c pathCase, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s %+v = %q, want %q", kind, c, got, want)
		}
	}
	for _, c := range cases.Entries {
		check("EntryPath", c, EntryPath(EntryRef{Type: c.Type, Slug: c.Slug, Lang: c.Lang, Homepage: c.Homepage}, langs), c.Path)
	}
	var taxonomies []model.Taxonomy
	for _, def := range cases.Taxonomies {
		taxonomies = append(taxonomies, model.Taxonomy(def))
	}
	m := testdb.TaxonomyModel(t, taxonomies...)
	for _, c := range cases.Terms {
		check("TermPath", c, TermPathForModel(TermRef{Taxonomy: c.Taxonomy, Slug: c.Slug, Lang: c.Lang}, langs, m), c.Path)
	}
	for _, c := range cases.Homes {
		check("HomePath", c, HomePath(c.Lang, langs), c.Path)
	}
	for _, c := range cases.Blogs {
		check("BlogPath", c, BlogPath(c.Lang, langs), c.Path)
	}
	for _, c := range cases.Paged {
		check("PagedPath", c, PagedPath(c.Base, c.Page), c.Path)
	}
	for _, c := range cases.Feeds {
		check("FeedPath", c, FeedPath(c.Lang), c.Path)
	}
	for _, c := range cases.Mirrors {
		check("MarkdownMirrorPath", c, MarkdownMirrorPath(c.Path), c.Mirror)
	}
	if len(cases.Entries) == 0 || len(cases.Mirrors) == 0 {
		t.Fatal("site-paths.json has no cases")
	}
}

func TestArchivePage(t *testing.T) {
	for _, tt := range []struct {
		base, path string
		page       int
		ok         bool
	}{
		{base: "/blog/", path: "/blog/", page: 1, ok: true},
		{base: "/blog/", path: "/blog/page/2/", page: 2, ok: true},
		{base: "/de/blog/", path: "/de/blog/page/12/", page: 12, ok: true},
		{base: "/category/news/", path: "/category/news/page/999999/", page: 999999, ok: true},
		{base: "/blog/", path: "/blog/page/1/", page: 1, ok: true},
		{base: "/blog/", path: "/blog", page: 1, ok: true},
		{base: "/blog/", path: "/blog/page/"},
		{base: "/blog/", path: "/blog/page/+2/"},
		{base: "/blog/", path: "/blog/page/0/"},
		{base: "/blog/", path: "/blog/page/02/"},
		{base: "/blog/", path: "/blog/page/x/"},
		{base: "/blog/", path: "/blog/page/1234567/"},
		{base: "/blog/", path: "/blog/page/2/3/"},
		{base: "/blog/", path: "/blog/page/2", page: 2, ok: true},
		{base: "/blog/", path: "/blog/hello/"},
	} {
		page, ok := ArchivePage(tt.base, tt.path)
		if page != tt.page || ok != tt.ok {
			t.Errorf("ArchivePage(%q, %q) = %d, %v; want %d, %v", tt.base, tt.path, page, ok, tt.page, tt.ok)
		}
	}
}

func TestMarkdownMirrorPage(t *testing.T) {
	for path, want := range map[string]string{
		"/index.md":         "/",
		"/about.md":         "/about/",
		"/de/blog/hallo.md": "/de/blog/hallo/",
		"/.md":              "",
		"/about/.md":        "",
		"/about/":           "",
	} {
		if got := MarkdownMirrorPage(path); got != want {
			t.Errorf("MarkdownMirrorPage(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestSitePathRoutesExist pins the addresses built here without a shared rule
// to the Astro route files that serve them.
func TestSitePathRoutesExist(t *testing.T) {
	pages := filepath.Join("..", "..", "..", "web", "src", "pages")
	for _, name := range []string{"rss-[lang].xml.ts", "sitemap-[lang].xml.ts", "sitemap-index.xml.ts", "[...path].md.ts"} {
		if _, err := os.Stat(filepath.Join(pages, name)); err != nil {
			t.Errorf("route %s: %v", name, err)
		}
	}
	if got := SitemapPath("de"); got != "/sitemap-de.xml" {
		t.Errorf("SitemapPath(de) = %q", got)
	}
}

func TestRendererOwnedFilePath(t *testing.T) {
	langs := []Language{{Code: "en", IsDefault: true}, {Code: "zz", URLPrefix: "zz"}}
	for path, want := range map[string]bool{
		"/robots.txt":              true,
		"/sitemap-index.xml":       true,
		"/sitemap-zz.xml":          true,
		"/rss-en.xml/":             true,
		"/llms.txt":                true,
		"/llms-full.txt":           true,
		"/AGENTS.md":               true,
		"/sitemap.md":              true,
		"/speculationrules.json":   true,
		"/.well-known/tdmrep.json": true,
		"/rss-fr.xml":              false,
		"/agents.md":               false,
		"/about/":                  false,
	} {
		if got := RendererOwnedFilePath(path, langs); got != want {
			t.Errorf("RendererOwnedFilePath(%q) = %v, want %v", path, got, want)
		}
	}
}

// Every fixed root route in web/src/pages must be listed, so a new public file
// cannot become an import redirect source unnoticed.
func TestRootFilePathsCoverWebPages(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "..", "web", "src", "pages"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name[0] == '_' || name[0] == '[' || filepath.Ext(name) != ".ts" || strings.HasSuffix(name, ".test.ts") {
			continue
		}
		path := "/" + strings.TrimSuffix(name, ".ts")
		if strings.Contains(path, "[lang]") {
			continue // covered per language by FeedPath and SitemapPath
		}
		if !rootFilePaths[path] {
			t.Errorf("web/src/pages/%s serves %s, which is missing from rootFilePaths", name, path)
		}
	}
}
