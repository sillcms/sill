package exports

import (
	"encoding/json"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestBodyHTML(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"marks and links",
			`[{"_type":"block","markDefs":[{"_key":"k","_type":"link","href":"/\\evil"},{"_key":"g","_type":"link","href":"https://a.example/?x=1&y=2"}],
				"children":[{"_type":"span","text":"x<y","marks":["em","k"]},{"_type":"span","text":"go","marks":["g"]}]}]`,
			`<p><a href="#"><em>x&lt;y</em></a><a href="https://a.example/?x=1&amp;y=2">go</a></p>`},
		{"lists close before other blocks",
			`[{"_type":"block","listItem":"number","children":[{"_type":"span","text":"1"}]},{"_type":"divider"},
				{"_type":"block","style":"h9","children":[{"_type":"span","text":"a\nb"}]}]`,
			`<ol><li>1</li></ol><hr><p>a<br>b</p>`},
		{"table with header",
			`[{"_type":"table","headerRow":true,"rows":[{"cells":["H"]},{"cells":["<c>"]}]}]`,
			`<table><thead><tr><th>H</th></tr></thead><tbody><tr><td>&lt;c&gt;</td></tr></tbody></table>`},
		{"code from children",
			`[{"_type":"codeBlock","children":[{"_type":"span","text":"a < b"}]},{"_type":"code","code":"x"}]`,
			`<pre><code>a &lt; b</code></pre><pre><code>x</code></pre>`},
		{"gallery, video and button",
			`[{"_type":"gallery","caption":"Two","images":[{"src":"/media/a.png","alt":"A","width":1,"height":1},{"src":"/media/b.png","alt":"","width":2,"height":2}]},
				{"_type":"video","url":"https://v.example/1","caption":"Clip"},{"_type":"button","text":"Go","href":"javascript:alert(1)"}]`,
			`<figure><img src="https://s.example/media/a.png" alt="A" width="1" height="1"><img src="https://s.example/media/b.png" alt="" width="2" height="2"><figcaption>Two</figcaption></figure>` +
				`<figure><a href="https://v.example/1">https://v.example/1</a><figcaption>Clip</figcaption></figure><p><a href="#">Go</a></p>`},
		{"integral float image dimensions keep the body",
			`[{"_type":"block","children":[{"_type":"span","text":"keep"}]},{"_type":"image","src":"/media/a.png","alt":"A","width":640.0,"height":480.0}]`,
			`<p>keep</p><figure><img src="https://s.example/media/a.png" alt="A" width="640" height="480"></figure>`},
		{"gallery item captions",
			`[{"_type":"gallery","caption":"Two","images":[{"src":"/media/a.png","alt":"A","caption":"First","width":1,"height":1},{"src":"/media/b.png","alt":"B","width":2,"height":2}]}]`,
			`<figure><figure><img src="https://s.example/media/a.png" alt="A" width="1" height="1"><figcaption>First</figcaption></figure>` +
				`<figure><img src="https://s.example/media/b.png" alt="B" width="2" height="2"></figure><figcaption>Two</figcaption></figure>`},
		{"one-image gallery item caption",
			`[{"_type":"gallery","caption":"Gallery","images":[{"src":"/media/a.png","alt":"A","caption":"First","width":1,"height":1}]}]`,
			`<figure><figure><img src="https://s.example/media/a.png" alt="A" width="1" height="1"><figcaption>First</figcaption></figure><figcaption>Gallery</figcaption></figure>`},
		{"phone and mail links, and an address visitors get no link to",
			`[{"_type":"block","markDefs":[{"_key":"p","_type":"link","href":"tel:+15550100"},{"_key":"m","_type":"link","href":"mailto:a@s.example"},{"_key":"s","_type":"link","href":"tel:+1 555 0100"}],
				"children":[{"_type":"span","text":"call","marks":["p"]},{"_type":"span","text":"mail","marks":["m"]},{"_type":"span","text":"no","marks":["s"]}]},
				{"_type":"button","text":"Call us","href":"tel:+15550100"}]`,
			`<p><a href="tel:+15550100">call</a><a href="mailto:a@s.example">mail</a><a href="#">no</a></p><p><a href="tel:+15550100">Call us</a></p>`},
		{"unknown blocks render nothing", `[{"_type":"widget"}]`, ``},
		{"sections are skipped until the site renders them",
			`[{"_type":"block","children":[{"_type":"span","text":"keep"}]},{"_type":"sectionHero","heading":"H","image":{"src":"/media/a.png","alt":"","width":1,"height":1},"buttons":[{"text":"Go","href":"/"}]},
				{"_type":"sectionCta","heading":"C","text":"t","style":"accent","button":{"text":"Go","href":"/"}},{"_type":"sectionCards","cards":[{"title":"a"},{"title":"b"}]}]`,
			`<p>keep</p>`},
	} {
		if got := bodyHTML([]byte(tc.body), "https://s.example"); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

func TestBodyHTMLUsesTheFirstDefinitionOfAMark(t *testing.T) {
	body := `[{"_type":"block","markDefs":[{"_key":"k","_type":"link","href":"/a"},{"_key":"k","_type":"link","href":"/b"}],"children":[{"text":"x","marks":["k"]}]}]`
	if got, want := bodyHTML([]byte(body), ""), `<p><a href="/a">x</a></p>`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A body stored before a save counted every use of an address.
func TestBodyHTMLDropsLinksASaveRefuses(t *testing.T) {
	address := "/" + strings.Repeat("a", 10<<10-1)
	const most = content.MaxBodyBytes / (10 << 10)
	block := `{"_type":"block","markDefs":[{"_key":"l","_type":"link","href":"` + address + `"},{"_key":"s","_type":"link","href":"/b"}],"children":[` +
		strings.Repeat(`{"text":"x","marks":["l"]},`, most/2) + `{"text":"end","marks":["s"]}]}`
	got := bodyHTML([]byte("["+block+","+block+","+block+"]"), "")
	if links, texts := strings.Count(got, address), strings.Count(got, "x"); links != most || texts != most/2*3 {
		t.Errorf("%d long links and %d texts, want %d and %d", links, texts, most, most/2*3)
	}
	if short := strings.Count(got, `<a href="/b">end</a>`); short != 3 {
		t.Errorf("%d short links, want 3", short)
	}
}

// Each pair is two texts of the same size, so the first may take a few times as
// long as the second, however slow the machine is.
func TestSpansHTMLWorkIsInLineWithTheText(t *testing.T) {
	const n = 10_000
	defs := make([]ptMarkDef, n)
	for i := range defs {
		defs[i] = ptMarkDef{Key: strconv.Itoa(i), Type: "link", Href: "/a"}
	}
	linked := func(key int) ptBlock {
		return ptBlock{MarkDefs: defs, Children: slices.Repeat([]ptSpan{{Text: "a", Marks: []string{strconv.Itoa(key)}}}, n)}
	}
	for name, pair := range map[string][2]ptBlock{
		"definitions": {linked(n - 1), linked(0)},
		"marks": {
			{Children: []ptSpan{{Text: strings.Repeat("a", 20*n), Marks: slices.Repeat([]string{"em"}, n)}}},
			{Children: slices.Repeat([]ptSpan{{Text: strings.Repeat("a", 20), Marks: []string{"em"}}}, n)},
		},
	} {
		took := func(bl ptBlock) time.Duration {
			start, left := time.Now(), content.MaxBodyBytes
			spansHTML(&strings.Builder{}, bl, &left)
			return time.Since(start)
		}
		var slow, most time.Duration
		for range 3 {
			most = 20 * max(took(pair[1]), 2*time.Millisecond)
			if slow = took(pair[0]); slow <= most {
				break
			}
		}
		if slow > most {
			t.Errorf("%s: took %v, want at most %v", name, slow, most)
		}
	}
}

func TestWXRTextDropsCharactersXMLForbids(t *testing.T) {
	var b strings.Builder
	tag(&b, "title", "a\x00b\x1bc\td")
	if got := b.String(); got != "<title>abc\td</title>\n" {
		t.Fatalf("tag = %q", got)
	}
}

type parsedItem struct {
	Title    string `xml:"title"`
	Creator  string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	GUID     string `xml:"guid"`
	Content  string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	Excerpt  string `xml:"http://wordpress.org/export/1.2/excerpt/ encoded"`
	Date     string `xml:"http://wordpress.org/export/1.2/ post_date"`
	DateGMT  string `xml:"http://wordpress.org/export/1.2/ post_date_gmt"`
	Status   string `xml:"http://wordpress.org/export/1.2/ status"`
	Category []struct {
		Domain   string `xml:"domain,attr"`
		Nicename string `xml:"nicename,attr"`
		Name     string `xml:",chardata"`
	} `xml:"category"`
	PostMeta []struct {
		Key   string `xml:"http://wordpress.org/export/1.2/ meta_key"`
		Value string `xml:"http://wordpress.org/export/1.2/ meta_value"`
	} `xml:"http://wordpress.org/export/1.2/ postmeta"`
}

type parsedWXR struct {
	Authors []struct {
		Login string `xml:"http://wordpress.org/export/1.2/ author_login"`
		Email string `xml:"http://wordpress.org/export/1.2/ author_email"`
		Name  string `xml:"http://wordpress.org/export/1.2/ author_display_name"`
	} `xml:"channel>author"`
	Terms []struct {
		Taxonomy string `xml:"http://wordpress.org/export/1.2/ term_taxonomy"`
		Slug     string `xml:"http://wordpress.org/export/1.2/ term_slug"`
		Parent   string `xml:"http://wordpress.org/export/1.2/ term_parent"`
		Name     string `xml:"http://wordpress.org/export/1.2/ term_name"`
	} `xml:"channel>term"`
	Items []parsedItem `xml:"channel>item"`
}

func parseWXR(t *testing.T, file string) parsedWXR {
	t.Helper()
	var doc parsedWXR
	if err := xml.Unmarshal([]byte(file), &doc); err != nil {
		t.Fatalf("not well-formed XML: %v\n%s", err, file)
	}
	return doc
}

func (it parsedItem) meta() map[string]string {
	m := map[string]string{}
	for _, pm := range it.PostMeta {
		m[pm.Key] = pm.Value
	}
	return m
}

func TestWXREscapesTextAndSplitsCDATA(t *testing.T) {
	site := wxrSite{url: "https://s.example", loc: time.UTC}
	tricky := `Tom & "Jerry" <b>'s ]]> end` + "\x01"
	e := content.Entry{ID: uuid.New(), Type: "post", Slug: "s", Lang: "en", Status: "published",
		Title: tricky, Excerpt: "a]]>b]]>c", Body: json.RawMessage(`[{"_type":"code","code":"x ]]> y"}]`),
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	tg := wxrTerm{ID: uuid.New(), Taxonomy: "tag", Slug: "t", Name: "A ]]> & B"}
	file := wxrHeader(site, nil, []wxrTerm{tg}) + wxrEntry(site, e, 1, []wxrTerm{tg}, 0) + wxrFooter
	doc := parseWXR(t, file)
	it := doc.Items[0]
	want := strings.TrimSuffix(tricky, "\x01")
	if it.Title != want || it.Excerpt != "a]]>b]]>c" || it.Content != "<pre><code>x ]]&gt; y</code></pre>" {
		t.Fatalf("item = %+v", it)
	}
	if len(it.Category) != 1 || it.Category[0].Name != "A ]]> & B" || it.Category[0].Domain != "post_tag" || doc.Terms[0].Name != "A ]]> & B" {
		t.Fatalf("terms = %+v / %+v", it.Category, doc.Terms)
	}
}

func TestWXRDatesAndGUID(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Skip("no time zone data:", err)
	}
	site := wxrSite{url: "https://s.example", loc: loc}
	published := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	pub := content.Entry{ID: uuid.New(), Status: "published", PublishedAt: &published, CreatedAt: published, UpdatedAt: published, Body: json.RawMessage(`[]`)}
	draft := content.Entry{ID: uuid.New(), Status: "draft", CreatedAt: published, UpdatedAt: published, Body: json.RawMessage(`[]`)}
	doc := parseWXR(t, wxrHeader(site, nil, nil)+wxrEntry(site, pub, 1, nil, 0)+wxrEntry(site, draft, 2, nil, 0)+wxrFooter)
	p, d := doc.Items[0], doc.Items[1]
	if p.Date != "2026-06-01 12:00:00" || p.DateGMT != "2026-06-01 09:00:00" {
		t.Fatalf("published dates = %q / %q, want local 12:00 and GMT 09:00", p.Date, p.DateGMT)
	}
	if d.Date != "2026-06-01 12:00:00" || d.DateGMT != "0000-00-00 00:00:00" || d.Status != "draft" {
		t.Fatalf("draft dates = %q / %q, want a floating GMT date", d.Date, d.DateGMT)
	}
	if p.GUID != "https://s.example/?sill_id="+pub.ID.String() || p.GUID == d.GUID {
		t.Fatalf("guids = %q, %q", p.GUID, d.GUID)
	}
}

func TestWXRAuthorsTermsAndSEO(t *testing.T) {
	site := wxrSite{url: "https://s.example", loc: time.UTC}
	parent := wxrTerm{ID: uuid.New(), Taxonomy: "category", Slug: "news", Name: "News"}
	child := wxrTerm{ID: uuid.New(), ParentID: &parent.ID, Taxonomy: "category", Slug: "local", Name: "Local"}
	ordered := orderTerms([]wxrTerm{child, parent})
	if ordered[0].ID != parent.ID {
		t.Fatalf("orderTerms put %s first, want the parent", ordered[0].Slug)
	}
	author := wxrAuthor{ID: uuid.New(), Name: "Ada <Admin>"}
	e := content.Entry{ID: uuid.New(), AuthorID: &author.ID, Status: "published", Body: json.RawMessage(`[]`),
		SEO: json.RawMessage(`{"title":"T","description":"D","robots":"noindex, follow","canonical":"/a","og_image":"/media/o.png"}`)}
	doc := parseWXR(t, wxrHeader(site, []wxrAuthor{author}, ordered)+wxrEntry(site, e, 1, []wxrTerm{child}, 7)+wxrFooter)
	if len(doc.Authors) != 1 || doc.Authors[0].Login != author.ID.String() || doc.Authors[0].Name != "Ada <Admin>" || doc.Authors[0].Email != "" {
		t.Fatalf("authors = %+v, want the user id as login and no email", doc.Authors)
	}
	if doc.Items[0].Creator != author.ID.String() {
		t.Fatalf("dc:creator = %q", doc.Items[0].Creator)
	}
	if len(doc.Terms) != 2 || doc.Terms[1].Slug != "local" || doc.Terms[1].Parent != "news" || doc.Terms[0].Taxonomy != "category" {
		t.Fatalf("terms = %+v", doc.Terms)
	}
	m := doc.Items[0].meta()
	for k, want := range map[string]string{
		"_yoast_wpseo_title": "T", "_yoast_wpseo_metadesc": "D", "_yoast_wpseo_canonical": "https://s.example/a",
		"_yoast_wpseo_opengraph-image": "https://s.example/media/o.png", "_yoast_wpseo_meta-robots-noindex": "1", "_thumbnail_id": "7",
	} {
		if m[k] != want {
			t.Errorf("meta %s = %q, want %q", k, m[k], want)
		}
	}
	if _, ok := m["_yoast_wpseo_meta-robots-nofollow"]; ok {
		t.Error("nofollow set for robots without it")
	}
}

func TestMediaKeys(t *testing.T) {
	e := content.Entry{
		Body: json.RawMessage(`[{"_type":"image","src":"/media/2026/a.png?w=2","width":640.0,"height":480.0},
			{"_type":"gallery","images":[{"src":"/media/b.jpg"},{"src":"https://x.example/c.png"}]},
			{"_type":"block","markDefs":[{"_key":"l","_type":"link","href":"/media/doc.pdf?download=1"},{"_key":"x","_type":"link","href":"https://other.example/media/other.pdf"}]},
			{"_type":"button","href":"https://s.example/media/button.pdf#page=1"}]`),
		SEO: json.RawMessage(`{"og_image":"https://s.example/media/o.png"}`),
	}
	want := []string{"2026/a.png", "b.jpg", "doc.pdf", "button.pdf", "o.png"}
	if got := mediaKeys(e, "https://s.example"); !slices.Equal(got, want) {
		t.Fatalf("mediaKeys = %v, want %v", got, want)
	}
}

// The database holds SEO fields that were saved before a check existed.
func TestExportLeavesOutStoredSEOThatASaveRefuses(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo)
		VALUES ($1, 'post', 'old', 'en', $1, 'draft', 'Old', '[]', $2)`, id,
		`{"title":"T","Robots":"noindex","Canonical":"//other.example/a/","OG_Image":"data:image/png;base64,AAAA","note":"kept"}`); err != nil {
		t.Fatal(err)
	}
	page, err := content.NewStore(pool, &testdb.Notifier{}).ExportPage(t.Context(), "", uuid.Nil, 10)
	if err != nil || len(page) != 1 {
		t.Fatalf("ExportPage = %d entries, %v", len(page), err)
	}
	site := wxrSite{url: "https://s.example", loc: time.UTC}
	m := parseWXR(t, wxrHeader(site, nil, nil)+wxrEntry(site, page[0], 1, nil, 0)+wxrFooter).Items[0].meta()
	want := map[string]string{"_yoast_wpseo_title": "T", "_yoast_wpseo_meta-robots-noindex": "1",
		"_yoast_wpseo_canonical": "", "_yoast_wpseo_opengraph-image": "", "_sill_seo": `{"Robots":"noindex","note":"kept","title":"T"}`}
	for key, value := range want {
		if m[key] != value {
			t.Errorf("meta %s = %q, want %q", key, m[key], value)
		}
	}
	// What the export carries can be saved again.
	in := content.Input{Type: "post", Slug: "old", Lang: "en", Title: "Old", Body: page[0].Body, SEO: json.RawMessage(m["_sill_seo"])}
	if err := in.Validate(); err != nil {
		t.Errorf("exported seo is refused on save: %v", err)
	}
}
