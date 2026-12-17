package importer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestInferPermalinkCommonStructures(t *testing.T) {
	date := time.Date(2024, 1, 8, 10, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name string
		link string
		want string
	}{
		{name: "post name", link: "https://wp.example.com/hello-world/", want: "/%postname%/"},
		{name: "year and month", link: "https://wp.example.com/2024/01/hello-world/", want: "/%year%/%monthnum%/%postname%/"},
		{name: "day and name", link: "https://wp.example.com/2024/01/08/hello-world/", want: "/%year%/%monthnum%/%day%/%postname%/"},
		{name: "fixed prefix", link: "https://wp.example.com/blog/hello-world/", want: "/blog/%postname%/"},
		{name: "post id segment", link: "https://wp.example.com/archives/101/hello-world/", want: "/archives/%post_id%/%postname%/"},
		{name: "no trailing slash", link: "https://wp.example.com/blog/hello-world", want: "/blog/%postname%"},
		{name: "plain query", link: "https://wp.example.com/?p=101", want: ""},
		{name: "renamed post", link: "https://wp.example.com/old-name/", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := InferPermalink(tt.link, "hello-world", "101", date); got != tt.want {
				t.Fatalf("InferPermalink = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPatternFromPermalink(t *testing.T) {
	for _, tt := range []struct {
		structure string
		pattern   string
		ok        bool
	}{
		{structure: "/%postname%/", pattern: "/{slug}", ok: true},
		{structure: "/%year%/%monthnum%/%postname%/", pattern: "/{year}/{month}/{slug}", ok: true},
		{structure: "/blog/%postname%/", pattern: "/blog/{slug}", ok: true},
		{structure: "/%year%/%monthnum%/%day%/%postname%/", pattern: "/{year}/{month}/{day}/{slug}", ok: true},
		{structure: "/%post_id%/", ok: false},
		{structure: "/%category%/%postname%/", ok: false},
	} {
		pattern, ok := PatternFromPermalink(tt.structure)
		if pattern != tt.pattern || ok != tt.ok {
			t.Errorf("PatternFromPermalink(%q) = %q, %v; want %q, %v", tt.structure, pattern, ok, tt.pattern, tt.ok)
		}
	}
}

func mappingKey(m PermalinkMapping) string {
	return m.Kind + ":" + m.SourceID
}

func TestScanPermalinkMappingsRepresentativeFixture(t *testing.T) {
	mappings, err := scanPermalinkMappings(context.Background(), strings.NewReader(string(readFixture(t))), "https://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	byKey := map[string]PermalinkMapping{}
	for _, m := range mappings {
		byKey[mappingKey(m)] = m
	}
	if len(mappings) != 12 {
		t.Fatalf("mapping count = %d, want 12: %+v", len(mappings), mappings)
	}
	for _, tt := range []struct {
		key  string
		src  string
		dest string
		out  string
	}{
		{key: "post:101", src: "/blog/hello-world/", dest: "/blog/hello-world/", out: "kept"},
		{key: "post:102", src: "/2024/03/dated-post/", dest: "/blog/dated-post/", out: "redirect"},
		{key: "post:104", src: "/blog/protected-post/", dest: "/blog/protected-post/", out: "unavailable"},
		{key: "page:201", src: "/about/", dest: "/about/", out: "kept"},
		{key: "page:202", src: "/", dest: "/", out: "kept"},
		{key: "category:11", src: "/category/news/", dest: "/category/news/", out: "kept"},
		{key: "category:12", src: "/category/news/updates/", dest: "/category/updates/", out: "redirect"},
		{key: "tag:21", src: "/tag/release/", dest: "/tag/release/", out: "kept"},
		{key: "tag:22", src: "/tag/featured/", dest: "/tag/featured/", out: "kept"},
		{key: "author:1", src: "/author/admin/", dest: "/blog/", out: "redirect"},
		{key: "author:2", src: "/author/editorjane/", dest: "/blog/", out: "redirect"},
		{key: "attachment:301", src: "/logo/", dest: "/blog/", out: "redirect"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			m, ok := byKey[tt.key]
			if !ok {
				t.Fatalf("mapping %s missing from %+v", tt.key, mappings)
			}
			if m.SourcePath != tt.src || m.DestinationPath != tt.dest || m.Outcome != tt.out {
				t.Fatalf("mapping = %+v, want source %q destination %q outcome %q", m, tt.src, tt.dest, tt.out)
			}
		})
	}
	if got := byKey["post:102"].Structure; got != "/%year%/%monthnum%/%postname%/" {
		t.Fatalf("dated post structure = %q", got)
	}
}

func TestScanPermalinkMappingsTermDefinitionAfterItemKeepsNumericIdentity(t *testing.T) {
	wxr := wxrTestDocument(`<item>
	<title>Post</title>
	<link>http://wp.example.com/2024/01/post/</link>
	<content:encoded><![CDATA[<p>post</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>10</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>post</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
	<category domain="category" nicename="updates"><![CDATA[Updates]]></category>
</item>`, `<wp:category>
	<wp:term_id>12</wp:term_id>
	<wp:category_nicename>updates</wp:category_nicename>
	<wp:category_parent>news</wp:category_parent>
	<wp:cat_name>Updates</wp:cat_name>
</wp:category>`, `<wp:category>
	<wp:term_id>11</wp:term_id>
	<wp:category_nicename>news</wp:category_nicename>
	<wp:category_parent></wp:category_parent>
	<wp:cat_name>News</wp:cat_name>
</wp:category>`)
	mappings, err := scanPermalinkMappings(context.Background(), strings.NewReader(wxr), "http://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	var term *PermalinkMapping
	for i := range mappings {
		if mappings[i].Kind == "category" && mappings[i].SourcePath == "/category/news/updates/" {
			term = &mappings[i]
		}
	}
	if term == nil {
		t.Fatalf("nested category mapping missing: %+v", mappings)
	}
	if term.SourceID != "12" || term.ObjectSourceID != "category:12" {
		t.Fatalf("nested category mapping = %+v, want numeric term identity", term)
	}
}

func TestScanPermalinkMappingsAttachmentFollowsParent(t *testing.T) {
	wxr := wxrTestDocument(`<item>
	<title>Parent post</title>
	<link>http://wp.example.com/2024/01/parent-post/</link>
	<content:encoded><![CDATA[<p>parent</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>10</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>parent-post</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
</item>`, `<item>
	<title>Image</title>
	<link>http://wp.example.com/2024/01/parent-post/image/</link>
	<content:encoded><![CDATA[]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>30</wp:post_id>
	<wp:post_date>2024-01-09 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-09 10:00:00</wp:post_modified_gmt>
	<wp:post_name>image</wp:post_name>
	<wp:status>inherit</wp:status>
	<wp:post_parent>10</wp:post_parent>
	<wp:post_type>attachment</wp:post_type>
	<wp:attachment_url>http://wp.example.com/wp-content/uploads/image.png</wp:attachment_url>
</item>`)
	mappings, err := scanPermalinkMappings(context.Background(), strings.NewReader(wxr), "http://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	var attachment *PermalinkMapping
	for i := range mappings {
		if mappings[i].Kind == "attachment" {
			attachment = &mappings[i]
		}
	}
	if attachment == nil {
		t.Fatalf("attachment mapping missing: %+v", mappings)
	}
	if attachment.SourcePath != "/2024/01/parent-post/image/" || attachment.DestinationPath != "/blog/parent-post/" || attachment.Outcome != "redirect" {
		t.Fatalf("attachment mapping = %+v", attachment)
	}
}

func TestScanPermalinkMappingsUnsafeAndPlainSources(t *testing.T) {
	wxr := wxrTestDocument(`<item>
	<title>Plain</title>
	<link>http://wp.example.com/?p=40</link>
	<content:encoded><![CDATA[<p>plain</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>40</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>plain</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
</item>`, `<item>
	<title>Unsafe</title>
	<link>http://wp.example.com//unsafe/</link>
	<content:encoded><![CDATA[<p>unsafe</p>]]></content:encoded>
	<excerpt:encoded><![CDATA[]]></excerpt:encoded>
	<wp:post_id>41</wp:post_id>
	<wp:post_date>2024-01-08 10:00:00</wp:post_date>
	<wp:post_modified_gmt>2024-01-08 10:00:00</wp:post_modified_gmt>
	<wp:post_name>unsafe</wp:post_name>
	<wp:status>publish</wp:status>
	<wp:post_type>post</wp:post_type>
</item>`)
	mappings, err := scanPermalinkMappings(context.Background(), strings.NewReader(wxr), "http://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	bySource := map[string]PermalinkMapping{}
	for _, m := range mappings {
		bySource[m.SourceID] = m
	}
	if got := bySource["40"]; got.Outcome != "unavailable" || got.DestinationPath != "/blog/plain/" || !strings.Contains(got.Reason, "query-based") {
		t.Fatalf("plain mapping = %+v", got)
	}
	if got := bySource["41"]; got.Outcome != "unavailable" || got.SourcePath != "//unsafe/" || !strings.Contains(got.Reason, "safe site path") {
		t.Fatalf("unsafe mapping = %+v", got)
	}
}

func categoryMappings(t *testing.T, defs ...string) map[string]PermalinkMapping {
	t.Helper()
	mappings, err := scanPermalinkMappings(context.Background(), strings.NewReader(wxrTestDocument(defs...)), "http://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	out := map[string]PermalinkMapping{}
	for _, m := range mappings {
		out[m.SourceID] = m
	}
	return out
}

func TestScanPermalinkMappingsBoundsCategoryAncestry(t *testing.T) {
	var deep []string
	for i := range maxCategoryAncestry + 2 {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("c%d", i-1)
		}
		deep = append(deep, wxrCategoryDef(100+i, fmt.Sprintf("c%d", i), parent))
	}
	byID := categoryMappings(t, deep...)
	if got := byID[strconv.Itoa(100+maxCategoryAncestry-1)]; got.Outcome != permalinkRedirectOutcome || strings.Count(got.SourcePath, "/") != maxCategoryAncestry+2 {
		t.Fatalf("category %d levels deep = %+v, want a redirect from its full path", maxCategoryAncestry, got)
	}
	for _, id := range []int{100 + maxCategoryAncestry, 100 + maxCategoryAncestry + 1} {
		if got := byID[strconv.Itoa(id)]; got.Outcome != permalinkUnavailableOutcome || got.SourcePath != "" || !strings.Contains(got.Reason, "nested more than") {
			t.Fatalf("category beyond the depth bound = %+v, want unavailable with a reason", got)
		}
	}

	long := strings.Repeat("x", 200)
	var wide []string
	for i := range 12 {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("%s%d", long, i-1)
		}
		wide = append(wide, wxrCategoryDef(200+i, fmt.Sprintf("%s%d", long, i), parent))
	}
	byID = categoryMappings(t, wide...)
	if got := byID["211"]; got.Outcome != permalinkUnavailableOutcome || !strings.Contains(got.Reason, "longer than") {
		t.Fatalf("category with an over-long path = %+v, want unavailable with a reason", got)
	}

	byID = categoryMappings(t, wxrCategoryDef(301, "a", "b"), wxrCategoryDef(302, "b", "c"), wxrCategoryDef(303, "c", "b"))
	for _, id := range []string{"301", "302", "303"} {
		if got := byID[id]; got.Outcome != permalinkUnavailableOutcome || !strings.Contains(got.Reason, "loops") {
			t.Fatalf("category %s in a parent cycle = %+v, want unavailable with a reason", id, got)
		}
	}
}

func TestPermalinkMappingsStopOnCancel(t *testing.T) {
	data := newPermalinkScanData()
	data.addTerm(permalinkTerm{kind: "category", sourceID: "1", nicename: "news", defined: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := data.mappings(ctx, "http://wp.example.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("mappings after cancel = %v, want context.Canceled", err)
	}
}

func TestScanPermalinkMappingsEscapedSources(t *testing.T) {
	links := map[int]string{
		50: "http://wp.example.com/a%2Fb/",
		51: "http://wp.example.com/nul%00/",
		52: "http://wp.example.com/bad%FF/",
		53: "http://wp.example.com/pct%25/",
		54: "http://wp.example.com/2024/01/%d7%a9%d7%9c%d7%95%d7%9d/",
	}
	var items []string
	for id, link := range links {
		items = append(items, wxrLinkedPost(id, fmt.Sprintf("post-%d", id), link))
	}
	byID := categoryMappings(t, items...)
	for _, id := range []string{"50", "51", "52", "53"} {
		got := byID[id]
		if got.Outcome != permalinkUnavailableOutcome || !strings.Contains(got.Reason, "escaped character") {
			t.Errorf("escaped link %s = %+v, want unavailable with a reason", links[mustAtoi(t, id)], got)
		}
		if strings.ContainsRune(got.SourcePath, 0) || !utf8.ValidString(got.SourcePath) {
			t.Errorf("escaped link %s kept source path %q, which PostgreSQL text refuses", id, got.SourcePath)
		}
	}
	if got := byID["54"]; got.Outcome != permalinkRedirectOutcome || got.SourcePath != "/2024/01/שלום/" {
		t.Errorf("escaped UTF-8 slug = %+v, want a redirect from the decoded path", got)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPermalinkNoticesForSubfolderSite(t *testing.T) {
	if got := permalinkNotices("https://example.com"); len(got) != 0 {
		t.Fatalf("root site notices = %q, want none", got)
	}
	got := permalinkNotices("https://example.com/news")
	if len(got) != 1 || !strings.Contains(got[0], "/news/") || !strings.Contains(got[0], "by hand") {
		t.Fatalf("subfolder site notices = %q, want one naming the folder", got)
	}
}

func TestWordpressTermSourcePathLengthLimit(t *testing.T) {
	for _, tc := range []struct {
		kind string
		n    int // nicename length
		ok   bool
	}{
		{"category", maxPermalinkSourceLen - len("/category/") - 1, true},
		{"category", maxPermalinkSourceLen - len("/category/"), false},
		{"tag", maxPermalinkSourceLen - len("/tag/") - 1, true},
		{"tag", maxPermalinkSourceLen - len("/tag/"), false},
	} {
		term := permalinkTerm{kind: tc.kind, nicename: strings.Repeat("a", tc.n)}
		path, reason := wordpressTermSourcePath(term, map[string]*permalinkTerm{})
		if tc.ok && (reason != "" || len(path) != maxPermalinkSourceLen) {
			t.Errorf("%s with a %d-byte name: path length %d, reason %q; want a %d-byte path", tc.kind, tc.n, len(path), reason, maxPermalinkSourceLen)
		}
		if !tc.ok && (path != "" || reason == "") {
			t.Errorf("%s with a %d-byte name: path length %d, reason %q; want it refused", tc.kind, tc.n, len(path), reason)
		}
	}
}

func TestInferPermalinkRefusesNULByte(t *testing.T) {
	date := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	if got := InferPermalink("http://wp.example.com/nul%00/post-10/", "post-10", "10", date); got != "" {
		t.Errorf("InferPermalink with %%00 in the path = %q; want \"\"", got)
	}
}
