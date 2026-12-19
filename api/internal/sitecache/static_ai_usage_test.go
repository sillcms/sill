package sitecache

import (
	"net/http"
	"testing"
)

const (
	siteSignal = "search=yes, ai-input=yes, ai-train=yes"
	pageSignal = "search=yes, ai-input=yes, ai-train=no"
)

func TestStaticPageBlockSetsThatPagesContentSignal(t *testing.T) {
	files := staticFixtureFiles()
	files["blog/hello/index.html"] = "<h1>hello</h1>"
	files["blog/other/index.html"] = "<h1>other</h1>"
	files["blog/other.md"] = "# Other\n"
	files["_headers"] = "/*\n  Content-Signal: " + siteSignal + "\n  X-Robots-Tag: noindex, nofollow\n\n" +
		"/speculationrules.json\n  Content-Type: application/speculationrules+json\n\n" +
		"/blog/hello/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/blog/hello.md\n  Content-Signal: " + pageSignal + "\n"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, tc := range []struct {
		path   string
		accept string
		want   string
	}{
		{"/blog/hello/", "", pageSignal},
		{"/blog/hello/index.html", "", pageSignal},
		{"/blog/hello.md", "", pageSignal},
		{"/blog/hello/", "text/markdown", pageSignal},
		{"/blog/other/", "", siteSignal},
		{"/blog/other.md", "", siteSignal},
		{"/about/", "", siteSignal},
		{"/", "", siteSignal},
		{"/missing/", "", siteSignal},
		{"/assets/site.css", "", ""},
	} {
		var headers map[string]string
		if tc.accept != "" {
			headers = map[string]string{"Accept": tc.accept}
		}
		_, header, _ := request(t, app, http.MethodGet, tc.path, headers)
		if got := header.Values("Content-Signal"); tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0] != tc.want) {
			t.Errorf("%s (Accept %q) Content-Signal = %q, want %q", tc.path, tc.accept, got, tc.want)
		}
		if got := header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Errorf("%s X-Robots-Tag = %q, want the site value on every response", tc.path, got)
		}
	}
}

// A block whose path is a pattern or anything but one exact page must not
// reach other pages, and may set nothing but Content-Signal.
func TestStaticPageBlocksNeverWiden(t *testing.T) {
	files := staticFixtureFiles()
	files["blog/hello/index.html"] = "<h1>hello</h1>"
	files["_headers"] = "/*\n  Content-Signal: " + siteSignal + "\n\n" +
		"/blog/*\n  Content-Signal: " + pageSignal + "\n\n" +
		"/:lang/*\n  Content-Signal: " + pageSignal + "\n\n" +
		"/blog/:slug/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/*/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/blog/../about/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/./about/\n  Content-Signal: " + pageSignal + "\n\n" +
		"//about/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/about\n  Content-Signal: " + pageSignal + "\n\n" +
		"/about /blog/hello/\n  Content-Signal: " + pageSignal + "\n\n" +
		"/blog/hello/\n  X-Robots-Tag: noindex\n  Cache-Control: no-store\n"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, path := range []string{"/", "/about/", "/blog/hello/", "/blog/hello.md", "/missing/"} {
		_, header, _ := request(t, app, http.MethodGet, path, nil)
		if got := header.Values("Content-Signal"); len(got) != 1 || got[0] != siteSignal {
			t.Errorf("%s Content-Signal = %q, want only the site value", path, got)
		}
		if got := header.Get("X-Robots-Tag"); got != "" {
			t.Errorf("%s X-Robots-Tag = %q, want none: a page block sets only Content-Signal", path, got)
		}
		if got := header.Get("Cache-Control"); got != "public, max-age=60" {
			t.Errorf("%s Cache-Control = %q, want the front door's own", path, got)
		}
	}
}

func TestParseSiteHeadersWithoutPageBlocksIsUnchanged(t *testing.T) {
	files := staticFixtureFiles()
	files["_headers"] = "/*\n  Content-Signal: " + siteSignal + "\n  Speculation-Rules: \"/speculationrules.json\"\n\n/speculationrules.json\n  Content-Type: application/speculationrules+json\n"
	_, buildDir := staticSite(t, files)
	got := parseSiteHeaders(buildDir + "/_headers")
	want := [][2]string{{"Content-Signal", siteSignal}, {"Speculation-Rules", `"/speculationrules.json"`}}
	if len(got.signals) != 0 || len(got.site) != len(want) || got.site[0] != want[0] || got.site[1] != want[1] {
		t.Fatalf("parseSiteHeaders = %+v, want site %v and no page signals", got, want)
	}
	if out := got.forFile(buildDir, buildDir+"/about/index.html"); len(out) != len(want) || &out[0] != &got.site[0] {
		t.Fatalf("forFile without page blocks = %v, want the site slice itself", out)
	}
}
