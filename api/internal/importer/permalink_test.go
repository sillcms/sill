package importer

import (
	"context"
	"strings"
	"testing"
	"time"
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
