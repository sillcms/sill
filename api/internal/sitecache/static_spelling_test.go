package sitecache

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"gocms/api/internal/redirects"
)

const (
	cafeDir = "blog/café/"
	cafeURL = "/blog/caf%C3%A9/"
)

// spellingFixture is a build with pages at canonical non-ASCII addresses.
func spellingFixture() map[string]string {
	files := staticFixtureFiles()
	files[cafeDir+"index.html"] = "<h1>café</h1>"
	files["blog/café.md"] = "# café\n"
	files["blog/tag/café/page/2/index.html"] = "<h1>tag page 2</h1>"
	return files
}

// needsExactNames skips on a disk that opens a file under other spellings of its
// name, as a Mac's does: the front door serves the file there, so no spelling is
// left to redirect. Linux CI runs these tests.
func needsExactNames(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "\u00e9"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"\u00c9", "e\u0301"} {
		if _, err := os.Stat(filepath.Join(dir, other)); err == nil {
			t.Skip("this disk opens a file under other spellings of its name")
		}
	}
}

// wantSpellingRedirect asserts one 301 to want, for GET and HEAD, and that the
// target is a page that answers rather than redirects again.
func wantSpellingRedirect(t *testing.T, files map[string]string, asked, want string) {
	t.Helper()
	needsExactNames(t)
	outputDir, _ := staticSite(t, files)
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, header, _ := request(t, app, method, asked, nil)
		if status != http.StatusMovedPermanently || header.Get("Location") != want {
			t.Fatalf("%s %s = %d Location %q, want 301 %q", method, asked, status, header.Get("Location"), want)
		}
	}
	if status, header, _ := request(t, app, http.MethodGet, want, nil); status != http.StatusOK {
		t.Fatalf("GET %s = %d Location %q, want 200", want, status, header.Get("Location"))
	}
	if len(notFound.hits) != 0 {
		t.Fatalf("recorded hits = %+v, want none", notFound.hits)
	}
}

func TestStaticRedirectsOtherSpellingsOfAPage(t *testing.T) {
	for name, asked := range map[string]string{
		"uppercase":               "/blog/CAF%C3%89/",
		"decomposed":              "/blog/cafe%CC%81/",
		"uppercase ASCII segment": "/BLOG/caf%C3%A9/",
		"no trailing slash":       "/blog/CAF%C3%89",
	} {
		t.Run(name, func(t *testing.T) {
			wantSpellingRedirect(t, spellingFixture(), asked, cafeURL)
		})
	}
}

func TestStaticRedirectsOtherSpellingsOfAMarkdownCopy(t *testing.T) {
	wantSpellingRedirect(t, spellingFixture(), "/blog/CAF%C3%89.md", "/blog/caf%C3%A9.md")
}

func TestStaticRedirectsOtherSpellingsOfATermPage(t *testing.T) {
	wantSpellingRedirect(t, spellingFixture(), "/blog/tag/CAF%C3%89/page/2/", "/blog/tag/caf%C3%A9/page/2/")
}

func TestStaticSpellingRedirectKeepsTheQuery(t *testing.T) {
	wantSpellingRedirect(t, spellingFixture(), "/blog/CAF%C3%89/?utm=A%20B&x=1", cafeURL+"?utm=A%20B&x=1")
}

func TestStaticUnknownAndMalformedSpellingsGetTheBuilt404(t *testing.T) {
	outputDir, buildDir := staticSite(t, spellingFixture())
	// A page that links out of the build is refused under its own name too.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "index.html"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(buildDir, "blog", "leak")); err != nil {
		t.Fatal(err)
	}
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, path := range []string{
		"/blog/NOTHERE/",
		"/blog/nothere/",
		"/blog/CAF%FF/",
		"/blog/CAF%25C3%2589/",
		"/_Headers",
		"/404.HTML/",
		"/blog/LEAK/",
	} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound || header.Get("Location") != "" {
			t.Errorf("GET %s = %d Location %q %q, want the 404", path, status, header.Get("Location"), body)
		}
	}
}

func TestStaticAnswersAFileUnderItsOwnName(t *testing.T) {
	files := spellingFixture()
	// Not a slug spelling to correct: the build holds it in capitals.
	files["Docs/index.html"] = "<h1>Docs</h1>"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for path, want := range map[string]string{
		cafeURL:            "<h1>café</h1>",
		"/blog/caf%c3%a9/": "<h1>café</h1>",
		"/Docs/":           "<h1>Docs</h1>",
		"/AGENTS.md":       "# Example\n\n## Setup\n",
	} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || string(body) != want {
			t.Errorf("GET %s = %d Location %q %q, want 200 %q", path, status, header.Get("Location"), body, want)
		}
	}
	if status, header, _ := request(t, app, http.MethodGet, "/Docs", nil); status != http.StatusMovedPermanently || header.Get("Location") != "/Docs/" {
		t.Errorf("GET /Docs = %d Location %q, want 301 /Docs/", status, header.Get("Location"))
	}
}

// A rule's source and the path it is looked up with are the address as sent.
func spellingRule(source string, onlyWhenMissing bool) map[string]redirects.Redirect {
	return map[string]redirects.Redirect{source: {SourcePath: source, Target: "/new/", Status: 302, OnlyWhenMissing: onlyWhenMissing}}
}

func TestStaticSpellingRedirectAndRedirectRules(t *testing.T) {
	const upper = "/blog/CAF%C3%89/"
	for name, tt := range map[string]struct {
		asked           string
		onlyWhenMissing bool
		status          int
		location        string
	}{
		"a rule comes first":                          {upper, false, http.StatusFound, "/new/"},
		"a rule for a missing page comes after":       {upper, true, http.StatusMovedPermanently, cafeURL},
		"a rule for a missing page still answers one": {"/blog/NOTHERE/", true, http.StatusFound, "/new/"},
	} {
		t.Run(name, func(t *testing.T) {
			needsExactNames(t)
			outputDir, _ := staticSite(t, spellingFixture())
			app, _ := newStaticTestApp(t, outputDir, spellingRule(tt.asked, tt.onlyWhenMissing), nil, nil)

			status, header, _ := request(t, app, http.MethodGet, tt.asked, nil)
			if status != tt.status || header.Get("Location") != tt.location {
				t.Fatalf("GET %s = %d Location %q, want %d %q", tt.asked, status, header.Get("Location"), tt.status, tt.location)
			}
		})
	}
}

// Extra slashes are cleaned away first, except for an address that has a rule
// waiting for a missing page. A spelling redirect from there would start "//"
// and name another host.
func TestStaticSpellingRedirectNeverNamesAnotherHost(t *testing.T) {
	needsExactNames(t)
	const asked = "/%2F%2FBLOG/caf%C3%A9/"
	outputDir, _ := staticSite(t, spellingFixture())
	app, _ := newStaticTestApp(t, outputDir, spellingRule(asked, true), nil, nil)

	status, header, _ := request(t, app, http.MethodGet, asked, nil)
	if status != http.StatusFound || header.Get("Location") != "/new/" {
		t.Fatalf("GET %s = %d Location %q, want the rule's 302 /new/", asked, status, header.Get("Location"))
	}
}

func TestStaticNotFoundBeaconSkipsASpellingThatRedirects(t *testing.T) {
	needsExactNames(t)
	outputDir, _ := staticSite(t, spellingFixture())
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, path := range []string{"/blog/CAF%C3%89/", "/blog/NOTHERE/"} {
		if status := postBeacon(t, app, `{"path":"`+path+`"}`, nil); status != http.StatusNoContent {
			t.Fatalf("beacon %s = %d, want 204", path, status)
		}
	}
	if notFound.recorded("/blog/CAF%C3%89/") || !notFound.recorded("/blog/NOTHERE/") {
		t.Errorf("logged paths = %q, want only /blog/NOTHERE/", notFound.paths)
	}
}
