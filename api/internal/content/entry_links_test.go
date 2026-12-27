package content_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/menus"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

const linkSiteURL = "https://site.test"

type linksFixture struct {
	*content.Store
	pool   *pgxpool.Pool
	editor *auth.User
	reader content.LinkReader
}

func newLinksFixture(t *testing.T) linksFixture {
	t.Helper()
	pool := testdb.Open(t)
	return linksFixture{
		Store: content.NewStore(pool, &testdb.Notifier{}), pool: pool,
		editor: &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor},
		reader: content.LinkReader{Menus: true, SiteURL: linkSiteURL},
	}
}

// linkText is a paragraph that links each address, with the address as its text.
func linkText(hrefs ...string) string {
	var spans, defs []string
	for i, h := range hrefs {
		spans = append(spans, fmt.Sprintf(`{"_type":"span","text":%q,"marks":["l%d"]}`, h, i))
		defs = append(defs, fmt.Sprintf(`{"_key":"l%d","_type":"link","href":%q}`, i, h))
	}
	return `{"_type":"block","children":[` + strings.Join(spans, ",") + `],"markDefs":[` + strings.Join(defs, ",") + `]}`
}

func linking(slug string, blocks ...string) content.Input {
	in := validInput(slug, "en")
	in.Body = json.RawMessage(`[` + strings.Join(blocks, ",") + `]`)
	return in
}

func (f linksFixture) create(t *testing.T, in content.Input) content.Entry {
	t.Helper()
	e, err := f.Create(t.Context(), in, f.editor)
	if err != nil {
		t.Fatalf("create %s: %v", in.Slug, err)
	}
	return e
}

func (f linksFixture) status(t *testing.T, id uuid.UUID, status string) {
	t.Helper()
	if _, err := f.SetStatus(t.Context(), id, status); err != nil {
		t.Fatalf("set %s: %v", status, err)
	}
}

func (f linksFixture) save(t *testing.T, id uuid.UUID, in content.Input) {
	t.Helper()
	if _, err := f.Save(t.Context(), id, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatalf("save %s: %v", in.Slug, err)
	}
}

func (f linksFixture) links(t *testing.T, id uuid.UUID) content.EntryLinkPage {
	t.Helper()
	e, err := f.GetForEdit(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.EntryLinks(t.Context(), e, f.reader, 50, 0)
	if err != nil {
		t.Fatalf("links: %v", err)
	}
	return page
}

func (f linksFixture) references(t *testing.T, id uuid.UUID, r content.LinkReader) content.ReferencePage {
	t.Helper()
	e, err := f.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.EntryReferences(t.Context(), e, r, 50, 0)
	if err != nil {
		t.Fatalf("references: %v", err)
	}
	return page
}

// from lists the ids that link to an entry, in the order of the answer.
func from(page content.ReferencePage) []uuid.UUID {
	ids := []uuid.UUID{}
	for _, r := range page.Data {
		ids = append(ids, r.ID)
	}
	return ids
}

func (f linksFixture) wantFrom(t *testing.T, what string, target uuid.UUID, want ...uuid.UUID) {
	t.Helper()
	got := from(f.references(t, target, f.reader))
	slices.SortFunc(got, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(got, want) {
		t.Errorf("%s: linked from %v, want %v", what, got, want)
	}
}

// Every block that the site renders a link from has a branch in
// entry_body_links, and a mark or address it does not render has none.
func TestBodyLinksOfEveryBlock(t *testing.T) {
	f := newLinksFixture(t)
	img := `{"src":"/media/a.png","alt":"Logo","width":1,"height":1`
	e := f.create(t, linking("links",
		`{"_type":"block","children":[{"_type":"span","text":"read "},{"_type":"span","text":"the ","marks":["a"]},{"_type":"span","text":"guide","marks":["strong","a"]}],
			"markDefs":[{"_key":"a","_type":"link","href":"/guide/"},{"_key":"unused","_type":"link","href":"/unused/"}]}`,
		linkText("javascript:alert(1)", "#top", "mailto:me@site.test", "tel:", "tel:+15550100"),
		`{"_type":"button","text":"Buy","href":"/buy/"}`,
		`{"_type":"sectionHero","heading":"H","buttons":[{"text":"Hero","href":"/hero/"}]}`,
		`{"_type":"sectionColumns","columns":[{"blocks":[`+linkText("/left/")+`]},{"blocks":[{"_type":"button","text":"Right","href":"/right/"}]}]}`,
		`{"_type":"sectionCards","buttons":[{"text":"All","href":"/all/"}],"cards":[{"title":"One","href":"/one/"},{"title":"Two","linkLabel":"More","href":"/two/"},{"title":"None"}]}`,
		`{"_type":"sectionCta","heading":"H","button":{"text":"Go","href":"/go/"}}`,
		`{"_type":"sectionFaq","items":[{"question":"Q","answer":[`+linkText("/answer/")+`]}],"buttons":[{"text":"Ask","href":"/ask/"}]}`,
		`{"_type":"sectionLogos","logos":[`+img+`,"href":"https://partner.test/a"},`+img+`}]}`,
		`{"_type":"importedHtml","html":"<a href=\"/old/\">old</a>","attrs":{"href":"/old/"}}`,
	))
	var got []string
	for _, l := range f.links(t, e.ID).Data {
		got = append(got, fmt.Sprintf("%d %s %s", *l.Block, l.Href, l.Text))
	}
	want := []string{"0 /guide/ the guide", "1 mailto:me@site.test mailto:me@site.test", "1 tel:+15550100 tel:+15550100", "2 /buy/ Buy", "3 /hero/ Hero", "4 /left/ /left/", "4 /right/ Right",
		"5 /one/ One", "5 /two/ More", "5 /all/ All", "6 /go/ Go", "7 /answer/ /answer/", "7 /ask/ Ask", "8 https://partner.test/a Logo"}
	if !slices.Equal(got, want) {
		t.Errorf("links = %q\nwant %q", got, want)
	}
}

// A body the API would refuse can still be stored, by an old version or an
// import, and must not stop a save or the background index.
func TestBodyLinksOfOddBodies(t *testing.T) {
	f := newLinksFixture(t)
	for _, body := range []string{`{}`, `"x"`, `[1,"x",null,[]]`, `[{"_type":"block","markDefs":{"_key":"a"},"children":"x"}]`,
		`[{"_type":"block","markDefs":[1,{"_type":"link","_key":1,"href":2}],"children":[2,{"marks":"a","text":3}]}]`,
		`[{"_type":"sectionCards","cards":["x",{"href":3}],"buttons":{"href":[]}},{"_type":"sectionCta","button":"x"},{"_type":"sectionColumns","columns":5}]`} {
		var n int
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_body_links($1::jsonb)`, body).Scan(&n); err != nil || n != 0 {
			t.Errorf("links of %s = %d, %v; want none", body, n, err)
		}
	}
}

// A paragraph can hold as many links and pieces of text as fit in a body. The
// time a save takes must grow with the body, not with its square.
func TestBodyLinksOfTheLargestParagraphs(t *testing.T) {
	f := newLinksFixture(t)
	long := strings.Repeat("x", 300)
	for _, tc := range []struct {
		name                string
		spans, marks, links int
		mark, text          string
		want                int
	}{
		{"a link per piece of text", 20000, 1, 20000, "l%d", "x", 20000},
		{"links that share a mark", 20000, 1, 20000, "l", "x", 20000},
		{"many links on one long text", 1, 16000, 16000, "l%d", strings.Repeat("x", 800000), 16000},
		{"many links on the same pieces", 10, 12000, 12000, "l%d", long, 12000},
		{"marks that are no link", 1, 200000, 1, "l%d", long, 1},
		{"one mark repeated", 1, 400000, 1, "l", long, 1},
		{"pieces without a mark", 80000, 0, 1, "l", "x", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mark := func(i int) string {
				if strings.Contains(tc.mark, "%d") {
					return fmt.Sprintf(tc.mark, i)
				}
				return tc.mark
			}
			var body strings.Builder
			body.WriteString(`[{"_type":"block","children":[`)
			for i := range tc.spans {
				marks := make([]string, tc.marks)
				for j := range marks {
					marks[j] = `"` + mark((i*tc.marks+j)%max(tc.links, tc.marks)) + `"`
				}
				if i > 0 {
					body.WriteByte(',')
				}
				fmt.Fprintf(&body, `{"text":%q,"marks":[%s]}`, tc.text, strings.Join(marks, ","))
			}
			body.WriteString(`],"markDefs":[`)
			for i := range tc.links {
				if i > 0 {
					body.WriteByte(',')
				}
				fmt.Fprintf(&body, `{"_key":%q,"_type":"link","href":"/a"}`, mark(i))
			}
			body.WriteString(`]}]`)
			if body.Len() > content.MaxBodyBytes {
				t.Fatalf("the body has %d bytes, more than a save accepts", body.Len())
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			start := time.Now()
			var n int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM entry_body_links($1::jsonb)`, body.String()).Scan(&n); err != nil || n != tc.want {
				t.Fatalf("%d links after %s, %v; want %d", n, time.Since(start).Round(time.Millisecond), err, tc.want)
			}
			t.Logf("%d bytes took %s", body.Len(), time.Since(start).Round(time.Millisecond))
		})
	}
}

func TestSaveWithThousandsOfLinksInOneParagraph(t *testing.T) {
	f := newLinksFixture(t)
	hrefs := make([]string, 15000)
	for i := range hrefs {
		hrefs[i] = fmt.Sprintf("/blog/p%d/", i)
	}
	in := linking("many", linkText(hrefs...))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	start := time.Now()
	e, err := f.Create(ctx, in, f.editor)
	if err != nil {
		t.Fatalf("save of %d bytes after %s: %v", len(in.Body), time.Since(start).Round(time.Millisecond), err)
	}
	t.Logf("%d bytes took %s", len(in.Body), time.Since(start).Round(time.Millisecond))
	if page := f.links(t, e.ID); page.Total != len(hrefs) || page.Data[1].Text != "/blog/p1/" {
		t.Errorf("links = %d, second %+v; want %d", page.Total, page.Data[1], len(hrefs))
	}
}

func TestLinkStates(t *testing.T) {
	f := newLinksFixture(t)
	published, _ := publishedEntry(t, f.Store, f.editor, "live")
	draft := f.create(t, validInput("draft", "en"))
	trashed := f.create(t, validInput("trashed", "en"))
	f.status(t, trashed.ID, "trash")
	deleted := f.create(t, validInput("deleted", "en"))
	if _, err := f.Delete(t.Context(), deleted.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	e := f.create(t, linking("states", linkText("/blog/live/", "/blog/draft", "https://SITE.test/blog/trashed/?a=1#b", "/blog/deleted/", "/blog/", "https://other.test/blog/live/")))

	page := f.links(t, e.ID)
	if page.Total != 6 || len(page.Data) != 6 {
		t.Fatalf("links = %+v, want 6", page)
	}
	for i, want := range []content.EntryLink{
		{State: "published", Path: "/blog/live/", EntryID: &published.ID, Title: published.Title, Type: "post", Lang: "en"},
		{State: "draft", Path: "/blog/draft/", EntryID: &draft.ID, Title: draft.Title, Type: "post", Lang: "en"},
		{State: "trash", Path: "/blog/trashed/", EntryID: &trashed.ID, Title: trashed.Title, Type: "post", Lang: "en"},
		{State: "deleted", Path: "/blog/deleted/", EntryID: &deleted.ID, Type: "post", Lang: "en"},
		{State: "no_entry"},
		{State: "external"},
	} {
		got := page.Data[i]
		if at := got.DeletedAt; (at != nil) != (want.State == "deleted") || at != nil && time.Since(*at) > time.Minute {
			t.Errorf("%s: deleted_at = %v", got.Href, at)
		}
		got.Field, got.Block, got.Href, got.Text, got.DeletedAt = "", nil, "", "", nil
		if a, b := asJSON(t, got), asJSON(t, want); a != b {
			t.Errorf("link %d = %s, want %s", i, a, b)
		}
	}

	// A new entry at the address takes over from the deleted one.
	f.create(t, validInput("deleted", "en"))
	if got := f.links(t, e.ID).Data[3]; got.State != "draft" || got.DeletedAt != nil {
		t.Errorf("link to a reused address = %+v, want the new draft", got)
	}

	second, err := f.EntryLinks(t.Context(), e, f.reader, 2, 4)
	if err != nil || second.Total != 6 || len(second.Data) != 2 || second.Data[0].Href != "/blog/" {
		t.Errorf("links 5 and 6 = %+v, %v", second, err)
	}
}

// An address looked up before it is saved reads as the link does once it is,
// for a reader who may open every entry and for one who may open only their own.
func TestLinkToReadsAsTheSavedLink(t *testing.T) {
	f := newLinksFixture(t)
	author := testdb.User(t, f.pool, "author")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('he', 'he') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	publishedEntry(t, f.Store, f.editor, "live")
	f.create(t, validInput("theirs", "en"))
	linkedPost(t, f.pool, "mine", "draft", author)
	f.create(t, validInput("shalom", "he"))
	gone := f.create(t, validInput("gone", "en"))
	if _, err := f.Delete(t.Context(), gone.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES (gen_random_uuid(), '/old', '/blog/live/', 301)`); err != nil {
		t.Fatal(err)
	}
	hrefs := []string{"/blog/live/", "/blog/live?a=1#b", "HTTPS://site.test/blog/live/", "/old", "/blog/theirs/", "/blog/mine/", "/he/blog/shalom/",
		"/he/blog/\u05e9\u05dc\u05d5\u05dd/", "/he/blog/%D7%A9%D7%9C%D7%95%D7%9D/", "/blog/gone/", "/blog/", "/nothing/", "/", "https://other.test/blog/live/", "mailto:me@site.test",
		"/blog//live/", "/blog/x/../live/", "/%", "/blog/live/%", "https://site.test/%", "https://user@site.test/blog/live/", "https://site.test:443/blog/live/", "https://site.test", "https://site.test?a=1"}
	e := f.create(t, linking("source", linkText(hrefs...)))
	states := map[string]bool{}
	for name, r := range map[string]content.LinkReader{"editor": f.reader, "author": {AuthorID: &author, SiteURL: linkSiteURL}} {
		page, err := f.EntryLinks(t.Context(), e, r, 50, 0)
		if err != nil || len(page.Data) != len(hrefs) {
			t.Fatalf("links = %+v, %v; want %d", page, err, len(hrefs))
		}
		for i, want := range page.Data {
			got, err := f.LinkTo(t.Context(), hrefs[i], r)
			if err != nil {
				t.Fatalf("%s: link to %s: %v", name, hrefs[i], err)
			}
			want.Field, want.Block, want.Text = "", nil, ""
			if a, b := asJSON(t, got), asJSON(t, want); a != b {
				t.Errorf("%s: link to %s = %s, saved it is %s", name, hrefs[i], a, b)
			}
			states[name+" "+got.State] = true
		}
	}
	for _, want := range []string{"editor published", "editor draft", "editor deleted", "editor no_entry", "editor external",
		"author published", "author draft", "author not_public", "author no_entry", "author external"} {
		if !states[want] {
			t.Errorf("no link read %s, got %v", want, states)
		}
	}
}

func TestLinkToOddAddresses(t *testing.T) {
	f := newLinksFixture(t)
	for href, want := range map[string]string{
		"": "external", "#top": "external", "blog/live/": "external", "//": "external", "//other.test/blog/live/": "external", "javascript:alert(1)": "external", "http://[": "external", "tel:+15550100": "external",
		"/%00/": "no_entry", "/blog/%00/": "no_entry", "/blog/%ff/": "no_entry", "/../../etc/passwd": "no_entry", "/" + strings.Repeat("a", 2000): "no_entry",
	} {
		if got, err := f.LinkTo(t.Context(), href, f.reader); err != nil || got.State != want {
			t.Errorf("link to %q = %+v, %v; want %s", href, got, err, want)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestIndexFollowsEveryWrite(t *testing.T) {
	f := newLinksFixture(t)
	a := f.create(t, validInput("a", "en"))
	b := f.create(t, validInput("b", "en"))
	e := f.create(t, linking("source", linkText("/blog/a/")))
	f.wantFrom(t, "after create", a.ID, e.ID)

	f.save(t, e.ID, linking("source", linkText("/blog/b/", "/blog/b/#more")))
	f.wantFrom(t, "a after a save", a.ID)
	f.wantFrom(t, "b after a save", b.ID, e.ID)

	f.status(t, e.ID, "published")
	f.save(t, e.ID, linking("source", linkText("/blog/a/")))
	f.wantFrom(t, "b while the live version links to it", b.ID, e.ID)
	if refs := f.references(t, a.ID, f.reader); len(refs.Data) != 1 || !refs.Data[0].DraftOnly {
		t.Errorf("a, linked from the working draft only = %+v, want draft_only", refs)
	}
	if refs := f.references(t, b.ID, f.reader); len(refs.Data) != 1 || refs.Data[0].DraftOnly {
		t.Errorf("b, linked from the live version = %+v, want no draft_only", refs)
	}
	if got := f.links(t, e.ID); len(got.Data) != 1 || got.Data[0].Href != "/blog/a/" {
		t.Errorf("links of an entry with a working draft = %+v, want the draft's", got)
	}

	edited, err := f.GetForEdit(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if edited, err = f.DiscardDraft(t.Context(), e.ID, edited.Version, f.editor); err != nil {
		t.Fatal(err)
	}
	f.wantFrom(t, "a after the draft is discarded", a.ID)
	f.save(t, e.ID, linking("source", linkText("/blog/a/")))
	if edited, err = f.GetForEdit(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PublishDraft(t.Context(), e.ID, edited.Version, f.editor); err != nil {
		t.Fatal(err)
	}
	f.wantFrom(t, "a after the draft is published", a.ID, e.ID)
	f.wantFrom(t, "b after the draft is published", b.ID)

	f.status(t, e.ID, "trash")
	f.wantFrom(t, "a when the source is in the trash", a.ID)
	f.status(t, e.ID, "draft")
	f.wantFrom(t, "a when the source is restored", a.ID, e.ID)
	if _, err := f.Delete(t.Context(), e.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	f.wantFrom(t, "a when the source is deleted", a.ID)
}

func TestReferencesByAddress(t *testing.T) {
	f := newLinksFixture(t)
	target, in := publishedEntry(t, f.Store, f.editor, "target")
	other, _ := publishedEntry(t, f.Store, f.editor, "other")
	var want []uuid.UUID
	for i, href := range []string{"/blog/target/", "/blog/target", "/blog//target/", "/blog/target/?x=1#y", "https://site.test/blog/target/", "http://Site.test/blog/target", "/exact/", "/exact", "/from/target", "/old/2020/target/", "/%d7%a9%d7%9c%d7%95%d7%9d/"} {
		want = append(want, f.create(t, linking(fmt.Sprintf("yes-%d", i), linkText(href))).ID)
	}
	for i, href := range []string{"/blog/target-2/", "/blog/targets/", "https://site.test.evil/blog/target/", "https://other.test/blog/target/", "/twice/", "/old/2020/other/", "/gone/", "/away/"} {
		f.create(t, linking(fmt.Sprintf("no-%d", i), linkText(href)))
	}
	f.create(t, linking("self-links-do-not-count", linkText("/blog/self-links-do-not-count/")))
	rules := redirects.NewStore(f.pool, &testdb.Notifier{})
	for _, r := range []redirects.Input{
		{SourcePath: "/exact/", Target: "/blog/target/?ref=1", Status: 301},
		{SourcePath: "/twice/", Target: "/exact/", Status: 301},
		{SourcePath: "/שלום/", Target: "/blog/target/?ref=2", Status: 301},
		{SourcePath: "/from/:slug", Target: "/blog/:slug/", Status: 302},
		{SourcePath: "/old/:year/*", Target: "https://site.test/blog/:splat", Status: 301},
		{SourcePath: "/gone/", Target: "/blog/target/", Status: 410},
		{SourcePath: "/away/", Target: "https://other.test/blog/target/", Status: 301},
	} {
		if _, err := rules.Create(t.Context(), r, nil); err != nil {
			t.Fatalf("redirect %s: %v", r.SourcePath, err)
		}
	}
	f.wantFrom(t, "target", target.ID, want...)
	f.wantFrom(t, "other", other.ID, f.at(t, "no-5"))
	for _, slug := range []string{"yes-6", "yes-10"} {
		if got := f.links(t, f.at(t, slug)).Data[0]; got.State != "published" || got.EntryID == nil || *got.EntryID != target.ID || got.Path != "/blog/target/" {
			t.Errorf("link through a redirect = %+v, want the target", got)
		}
	}
	for _, slug := range []string{"no-4", "no-6"} {
		if got := f.links(t, f.at(t, slug)).Data[0]; got.State != "no_entry" {
			t.Errorf("link %s = %+v, want no_entry", got.Href, got)
		}
	}

	// A published entry that moves leaves a redirect, so its links still count.
	in.Slug = "moved"
	f.save(t, target.ID, in)
	edited, err := f.GetForEdit(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PublishDraft(t.Context(), target.ID, edited.Version, f.editor); err != nil {
		t.Fatal(err)
	}
	if got := f.links(t, f.at(t, "yes-0")).Data[0]; got.EntryID == nil || *got.EntryID != target.ID || got.Path != "/blog/moved/" {
		t.Errorf("link to the old address = %+v, want the moved entry", got)
	}
	f.wantFrom(t, "a new address nothing links to but the redirect", target.ID, want[:6]...)

	// A redirect that takes the address away takes the links with it.
	if _, err := rules.Create(t.Context(), redirects.Input{SourcePath: "/blog/other/", Target: "/blog/moved/", Status: 301}, nil); err != nil {
		t.Fatal(err)
	}
	source := f.create(t, linking("to-other", linkText("/blog/other/")))
	f.wantFrom(t, "other behind a redirect, linked through another one", other.ID, f.at(t, "no-5"))
	f.wantFrom(t, "where the redirect goes", target.ID, append(want[:6:6], source.ID)...)
}

// The editor asks for the references each time it opens an entry, so the time
// must not depend on how many pattern redirects a site has.
func TestReferencesWithThousandsOfPatterns(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status)
		SELECT gen_random_uuid(), s.path, '/blog/target/', 301 FROM generate_series(1, 2500) n,
			LATERAL (VALUES ('/old-' || n || '/*'), ('/:lang/was-' || n || '/:slug')) s (path)`); err != nil {
		t.Fatal(err)
	}
	f.linkingPosts(t, 100, 10, "/old-")
	f.linkingPosts(t, 900, 10, "/other/")
	// With the statistics of a live database, PostgreSQL picks other plans.
	if _, err := f.pool.Exec(t.Context(), `ANALYZE entry_links; ANALYZE entries`); err != nil {
		t.Fatal(err)
	}
	e, err := f.Get(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	page, err := f.EntryReferences(ctx, e, f.reader, 50, 0)
	if err != nil {
		t.Fatalf("references after %s: %v", time.Since(start).Round(time.Millisecond), err)
	}
	t.Logf("took %s", time.Since(start).Round(time.Millisecond))
	if page.Total != 100 {
		t.Errorf("references = %d, want 100", page.Total)
	}
}

// linkingPosts adds published posts with links to addresses that start with
// prefix, each a different one.
func (f linksFixture) linkingPosts(t *testing.T, posts, links int, prefix string) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		SELECT gen_random_uuid(), 'post', md5($3 || n), 'en', gen_random_uuid(), 'published', 'Old', (SELECT jsonb_agg(jsonb_build_object('_type', 'button', 'text', 'Go',
			'href', $3 || n || '/a' || i || '/')) FROM generate_series(1, $2::int) i)
		FROM generate_series(1, $1::int) n`, posts, links, prefix); err != nil {
		t.Fatal(err)
	}
}

func (f linksFixture) at(t *testing.T, slug string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT id FROM entries WHERE slug = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("entry %s: %v", slug, err)
	}
	return id
}

func TestReferencesToTheHomepage(t *testing.T) {
	f := newLinksFixture(t)
	page := func(slug string) content.Entry {
		in := validInput(slug, "en")
		in.Type = "page"
		e := f.create(t, in)
		f.status(t, e.ID, "published")
		return e
	}
	home, chosen := page("home"), page("welcome")
	source := f.create(t, linking("source", linkText("/", "https://site.test")))
	f.wantFrom(t, "the page with slug home", home.ID, source.ID)
	f.wantFrom(t, "another page", chosen.ID)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)
		ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`, chosen.ID); err != nil {
		t.Fatal(err)
	}
	f.wantFrom(t, "the page with slug home, not chosen", home.ID)
	f.wantFrom(t, "the chosen homepage", chosen.ID, source.ID)
	if got := f.links(t, source.ID).Data; *got[0].EntryID != chosen.ID || got[0].Path != "/" || *got[1].EntryID != chosen.ID {
		t.Errorf("links to the root = %+v, want the chosen homepage at /", got)
	}
}

func TestReferencesFromMenus(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	store := menus.NewStore(f.pool, &testdb.Notifier{})
	address, elsewhere := "https://site.test/blog/target/#x", "/blog/elsewhere/"
	put := func(location string, items ...menus.Item) menus.Menu {
		m, err := store.Put(t.Context(), location, "en", menus.Input{Name: location, Items: items})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	byID := put("a-main", menus.Item{Label: "Group", Children: []menus.Item{{Label: "T", EntryID: &target.ID}, {Label: "Again", EntryID: &target.ID}}})
	byURL := put("b-footer", menus.Item{Label: "T", URL: &address})
	put("c-other", menus.Item{Label: "O", URL: &elsewhere})
	source := f.create(t, linking("source", linkText("/blog/target/")))

	page := f.references(t, target.ID, f.reader)
	if got := from(page); !slices.Equal(got, []uuid.UUID{byID.ID, byURL.ID, source.ID}) || page.Total != 3 {
		t.Errorf("references = %+v, want both menus and then the entry", page)
	}
	if m := page.Data[0]; m.Kind != "menu" || m.Title != "a-main" || m.Location != "a-main" || m.Lang != "en" {
		t.Errorf("menu = %+v", m)
	}
	put("a-main")
	f.wantFrom(t, "after the menu is emptied", target.ID, byURL.ID, source.ID)
}

func TestReferencesShowOnlyWhatTheReaderMayOpen(t *testing.T) {
	f := newLinksFixture(t)
	author := testdb.User(t, f.pool, "author")
	mine, theirs, draft := linkedPost(t, f.pool, "mine", "published", author), linkedPost(t, f.pool, "theirs", "published", f.editor.ID), linkedPost(t, f.pool, "secret", "draft", f.editor.ID)
	source := f.create(t, linking("editors-source", linkText("/blog/mine/", "/blog/theirs/", "/blog/secret/")))
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET body = $2 WHERE id = $1`, mine, `[`+linkText("/blog/mine/", "/blog/theirs/", "/blog/secret/")+`]`); err != nil {
		t.Fatal(err)
	}
	if _, err := menus.NewStore(f.pool, &testdb.Notifier{}).Put(t.Context(), "main", "en", menus.Input{Name: "Main", Items: []menus.Item{{Label: "T", EntryID: &mine}}}); err != nil {
		t.Fatal(err)
	}
	r := content.LinkReader{AuthorID: &author, SiteURL: linkSiteURL}
	page := f.references(t, mine, r)
	if len(page.Data) != 0 || page.Total != 0 || page.RestrictedEntries != 1 || page.RestrictedMenus != 1 {
		t.Errorf("an author sees %+v, want one entry and one menu counted and none named", page)
	}
	if raw := asJSON(t, page); strings.Contains(raw, source.ID.String()) || strings.Contains(raw, "Main") {
		t.Errorf("the answer names what the author may not open: %s", raw)
	}
	e, err := f.GetForEdit(t.Context(), mine)
	if err != nil {
		t.Fatal(err)
	}
	links, err := f.EntryLinks(t.Context(), e, r, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if l := links.Data[0]; l.Title != "mine" || l.Restricted {
		t.Errorf("link to the author's own entry = %+v", l)
	}
	if l := links.Data[1]; !l.Restricted || l.State != "published" || l.Path != "/blog/theirs/" || l.Title != "" || l.EntryID != nil {
		t.Errorf("link to another's published entry = %+v, want its state and address only", l)
	}
	if l := links.Data[2]; !l.Restricted || l.State != "not_public" || l.Path != "" || l.Title != "" || l.EntryID != nil {
		t.Errorf("link to another's draft = %+v, want not_public and nothing else", l)
	}
	if raw := asJSON(t, links); strings.Contains(raw, theirs.String()) || strings.Contains(raw, draft.String()) {
		t.Errorf("the answer names what the author may not open: %s", raw)
	}

	// Visitors cannot open a published entry whose language is switched off.
	t.Cleanup(func() { testdb.RemoveLanguages(t, f.pool, "x-off") })
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('x-off', 'x-off', false) ON CONFLICT (code) DO UPDATE SET active = false`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET lang = 'x-off' WHERE id = $1`, theirs); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET body = $2 WHERE id = $1`, mine, `[`+linkText("/x-off/blog/theirs/")+`]`); err != nil {
		t.Fatal(err)
	}
	if links, err = f.EntryLinks(t.Context(), e, r, 50, 0); err != nil {
		t.Fatal(err)
	}
	if l := links.Data[0]; !l.Restricted || l.State != "not_public" || l.Path != "" {
		t.Errorf("link to another's entry in a switched-off language = %+v, want not_public and nothing else", l)
	}
}

// An entry that is gone says no more to someone who could not open it than it
// did before, and its author still sees which one it was.
func TestLinksToDeletedEntriesOfOthers(t *testing.T) {
	f := newLinksFixture(t)
	person := model.Type{Key: "person", Label: "person", Singular: "person", Plural: "persons", Icon: "box", URLPattern: "/people/{slug}", ListColumns: []string{"title"}}
	event := model.Type{Key: "event", Label: "event", Singular: "event", Plural: "events", Icon: "box", URLPattern: "/events/{slug}", ListColumns: []string{"title"}, Fields: []model.Field{
		model.References("speakers", "person"),
	}}
	m, err := model.New(person, event)
	if err != nil {
		t.Fatal(err)
	}
	f.Store = content.NewStore(f.pool, &testdb.Notifier{}).WithModel(m)
	author := testdb.User(t, f.pool, "author")
	people := func(slug string, by uuid.UUID) uuid.UUID {
		in := validInput(slug, "en")
		in.Type = "person"
		e := f.create(t, in)
		if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, e.ID, by); err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	theirs, mine := people("secret-new-chief", f.editor.ID), people("my-draft", author)
	in := linking("talk", linkText("/people/secret-new-chief/", "/people/my-draft/"))
	in.Type = "event"
	in.Fields = json.RawMessage(fmt.Sprintf(`{"speakers":[%q,%q]}`, theirs, mine))
	talk := f.create(t, in)
	for _, id := range []uuid.UUID{theirs, mine} {
		if _, err := f.Delete(t.Context(), id, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	read := func(r content.LinkReader) []content.EntryLink {
		t.Helper()
		page, err := f.EntryLinks(t.Context(), talk, r, 50, 0)
		if err != nil || len(page.Data) != 4 {
			t.Fatalf("links = %+v, %v; want 4", page, err)
		}
		return page.Data
	}
	got := read(content.LinkReader{AuthorID: &author, SiteURL: linkSiteURL})
	if l := got[0]; l.State != "no_entry" || l.DeletedAt != nil || l.EntryID != nil || l.Path != "" || l.Restricted {
		t.Errorf("link to the address of another's deleted draft = %+v, want no_entry and nothing else", l)
	}
	if l := got[2]; l.State != "deleted" || l.DeletedAt == nil || !l.Restricted || l.Path != "" || l.Type != "" || l.Lang != "" {
		t.Errorf("reference to another's deleted draft = %+v, want deleted and its date only", l)
	}
	for _, l := range []content.EntryLink{got[1], got[3]} {
		if l.State != "deleted" || l.DeletedAt == nil || l.Path != "/people/my-draft/" || l.Restricted {
			t.Errorf("link to the author's own deleted entry = %+v, want its address", l)
		}
	}
	for i, l := range read(f.reader) {
		if l.State != "deleted" || l.DeletedAt == nil || l.Path == "" || l.Restricted {
			t.Errorf("link %d for a reader who may open every entry = %+v, want the address", i, l)
		}
	}
}

func linkedPost(t *testing.T, pool *pgxpool.Pool, slug, status string, by uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, author_id)
		VALUES ($1, 'post', $2, 'en', $1, $3, $2, $4)`, id, slug, status, by); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLinksInCustomFields(t *testing.T) {
	f := newLinksFixture(t)
	person := model.Type{Key: "person", Label: "person", Singular: "person", Plural: "persons", Icon: "box", URLPattern: "/people/{slug}", ListColumns: []string{"title"}}
	event := model.Type{Key: "event", Label: "event", Singular: "event", Plural: "events", Icon: "box", URLPattern: "/events/{slug}", ListColumns: []string{"title"}, Fields: []model.Field{
		model.References("speakers", "person"), model.Reference("host", "person").Was("chair"), model.URL("page"),
	}}
	m, err := model.New(person, event)
	if err != nil {
		t.Fatal(err)
	}
	f.Store = content.NewStore(f.pool, &testdb.Notifier{}).WithModel(m)
	people := map[string]content.Entry{}
	for _, name := range []string{"ada", "grace", "joan"} {
		in := validInput(name, "en")
		in.Type = "person"
		people[name] = f.create(t, in)
	}
	in := linking("talk", linkText("/people/ada/"))
	in.Type = "event"
	in.Fields = json.RawMessage(fmt.Sprintf(`{"speakers":[%q,%q],"host":%q,"page":"https://site.test/people\\x/../joan/?a"}`, people["ada"].ID, people["grace"].ID, people["grace"].ID))
	talk := f.create(t, in)
	// Stored before the field was renamed.
	in = validInput("old-talk", "en")
	in.Type = "event"
	old := f.create(t, in)
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET fields = jsonb_build_object('chair', $2::text) WHERE id = $1`, old.ID, people["ada"].ID.String()); err != nil {
		t.Fatal(err)
	}

	f.wantFrom(t, "ada", people["ada"].ID, talk.ID, old.ID)
	f.wantFrom(t, "grace", people["grace"].ID, talk.ID)
	f.wantFrom(t, "joan", people["joan"].ID, talk.ID)

	if _, err := f.Delete(t.Context(), people["grace"].ID, f.editor); err != nil {
		t.Fatal(err)
	}
	var got []string
	page := f.links(t, talk.ID)
	for _, l := range page.Data {
		got = append(got, l.Field+" "+l.State+" "+l.Path)
	}
	if want := []string{"body draft /people/ada/", "speakers draft /people/ada/", "speakers deleted /people/grace/", "host deleted /people/grace/", "page draft /people/joan/"}; !slices.Equal(got, want) || page.Total != 5 {
		t.Errorf("links = %q of %d, want %q", got, page.Total, want)
	}
	e, err := f.GetForEdit(t.Context(), talk.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ limit, offset, want int }{{2, 0, 2}, {2, 4, 1}, {2, 9, 0}, {1, 1, 1}} {
		if p, err := f.EntryLinks(t.Context(), e, f.reader, tc.limit, tc.offset); err != nil || len(p.Data) != tc.want || p.Total != 5 {
			t.Errorf("limit %d offset %d = %+v, %v; want %d rows of 5", tc.limit, tc.offset, p, err, tc.want)
		}
	}
}

// Entries saved before the index existed get in through the job, in batches,
// and until it is done every answer says it is not complete.
func TestIndexLinksOfOlderEntries(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		SELECT gen_random_uuid(), 'post', 'old-' || n, 'en', gen_random_uuid(), 'published', 'Old', $1::jsonb FROM generate_series(1, 230) n`, `[`+linkText("/blog/target/")+`]`); err != nil {
		t.Fatal(err)
	}
	f.save(t, f.at(t, "old-1"), linking("old-1", linkText("/blog/target/", "/blog/draft/")))
	if _, err := f.pool.Exec(t.Context(), `DELETE FROM entry_links`); err != nil {
		t.Fatal(err)
	}
	if page := f.references(t, target.ID, f.reader); page.Complete || page.Total != 0 {
		t.Fatalf("before the job = %+v, want nothing and complete false", page)
	}
	if page := f.links(t, target.ID); page.Complete {
		t.Error("links before the job say complete")
	}

	// A run that stops keeps what it committed, and the next goes on from there.
	if _, err := f.pool.Exec(t.Context(), `CREATE OR REPLACE FUNCTION stop_index() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF (SELECT count(*) FROM entry_links WHERE NOT in_draft) > 150 THEN RAISE 'stopped'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER stop_index AFTER INSERT ON entry_links FOR EACH ROW EXECUTE FUNCTION stop_index()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dropStopIndex(t, f.pool) })
	if err := f.IndexLinks(t.Context()); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("stopped run = %v", err)
	}
	if page := f.references(t, target.ID, f.reader); page.Complete || page.Total < 99 || page.Total > 100 {
		t.Fatalf("after one batch complete = %v, total = %d; want false and about 100", page.Complete, page.Total)
	}
	dropStopIndex(t, f.pool)
	if err := f.IndexLinks(t.Context()); err != nil {
		t.Fatal(err)
	}
	page := f.references(t, target.ID, f.reader)
	if !page.Complete || page.Total != 230 || len(page.Data) != 50 {
		t.Errorf("after the job complete = %v, total = %d, rows = %d; want true, 230 and 50", page.Complete, page.Total, len(page.Data))
	}
	if links := f.links(t, f.at(t, "old-1")); len(links.Data) != 2 {
		t.Errorf("links of a working draft after the job = %+v, want 2", links)
	}
}

func dropStopIndex(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.WithoutCancel(t.Context()), `DROP TRIGGER IF EXISTS stop_index ON entry_links; DROP FUNCTION IF EXISTS stop_index()`); err != nil {
		t.Fatal(err)
	}
}

// A save during the job must win: the job waits for it and indexes what it wrote.
func TestIndexLinksWaitsForASave(t *testing.T) {
	f := newLinksFixture(t)
	a, _ := publishedEntry(t, f.Store, f.editor, "a")
	source := f.create(t, validInput("source", "en"))
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `UPDATE entries SET body = $2 WHERE id = $1`, source.ID, `[`+linkText("/blog/a/")+`]`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.IndexLinks(t.Context()) }()
	waitForLock(t, f.pool)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.wantFrom(t, "the entry saved during the job", a.ID, source.ID)
}

func waitForLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for range 200 {
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE NOT l.granted AND a.datname = current_database())`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the job never waited for the save")
}

// Links that share one text each store a copy, so one body may not keep more
// than 256 KiB of it. An ordinary body keeps every text.
func TestLinkTextOfOneBodyIsLimited(t *testing.T) {
	f := newLinksFixture(t)
	var defs, marks []string
	for i := range 33000 {
		marks = append(marks, fmt.Sprintf(`"%d"`, i))
		defs = append(defs, fmt.Sprintf(`{"_key":"%d","_type":"link","href":"/%d"}`, i, i))
	}
	crafted := linking("shared-text", fmt.Sprintf(`{"_type":"block","children":[{"_type":"span","text":%q,"marks":[%s]}],"markDefs":[%s]}`,
		strings.Repeat("𝕏", 300), strings.Join(marks, ","), strings.Join(defs, ",")))
	var before string
	if err := f.pool.QueryRow(t.Context(), `SELECT pg_current_wal_insert_lsn()::text`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	e := f.create(t, crafted)
	var rows, textBytes, rowBytes, walBytes int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*), sum(octet_length(link_text)), sum(pg_column_size(l.*)),
		pg_wal_lsn_diff(pg_current_wal_insert_lsn(), $2::pg_lsn)::bigint FROM entry_links l WHERE entry_id = $1`, e.ID, before).Scan(&rows, &textBytes, &rowBytes, &walBytes); err != nil {
		t.Fatal(err)
	}
	t.Logf("body %d bytes: %d rows of %d bytes, %d of them text; %d bytes of write-ahead log for the save", len(crafted.Body), rows, rowBytes, textBytes, walBytes)
	if rows != 33000 || textBytes > 256<<10 {
		t.Errorf("rows = %d with %d bytes of text, want 33000 with at most %d", rows, textBytes, 256<<10)
	}
	if got := f.links(t, e.ID).Data[0].Text; utf8.RuneCountInString(got) != 300 {
		t.Errorf("first link's text has %d characters, want 300", utf8.RuneCountInString(got))
	}

	ordinary := make([]string, 500)
	for i := range ordinary {
		ordinary[i] = fmt.Sprintf("/blog/%s-%d/", strings.Repeat("y", 100), i)
	}
	o := f.create(t, linking("ordinary", linkText(ordinary...)))
	var kept int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entry_links WHERE entry_id = $1 AND link_text = href`, o.ID).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != len(ordinary) {
		t.Errorf("%d of %d links kept their text", kept, len(ordinary))
	}
}

func TestLinkTextOfOneMarkIsCutBeforeItIsCopied(t *testing.T) {
	f := newLinksFixture(t)
	spans := strings.Repeat(fmt.Sprintf(`{"_type":"span","text":%q,"marks":["a"]},`, strings.Repeat("y", 300)), 200)
	defs := strings.Repeat(`{"_key":"a","_type":"link","href":"/a/"},`, 2000)
	f.Store = content.NewStore(testdb.OpenWithParam(t, f.pool, "temp_file_limit", "20MB"), &testdb.Notifier{})
	e := f.create(t, linking("one-mark", `{"_type":"block","children":[`+strings.TrimSuffix(spans, ",")+`],"markDefs":[`+strings.TrimSuffix(defs, ",")+`]}`))
	page := f.links(t, e.ID)
	if page.Total != 2000 || page.Data[0].Text != strings.Repeat("y", 300) {
		t.Errorf("links = %d, the first with %d bytes of text, want 2000 with 300", page.Total, len(page.Data[0].Text))
	}
}

func TestBodyLinksInReadingOrder(t *testing.T) {
	f := newLinksFixture(t)
	e := f.create(t, linking("order", `{"_type":"block","children":[
		{"_type":"span","text":"one","marks":["a"]},{"_type":"span","text":" and "},
		{"_type":"span","text":"two","marks":["b"]},{"_type":"span","text":" again","marks":["a"]}],
		"markDefs":[{"_key":"b","_type":"link","href":"/two/"},{"_key":"a","_type":"link","href":"/one/"}]}`))
	var got []string
	for _, l := range f.links(t, e.ID).Data {
		got = append(got, l.Href+" "+l.Text)
	}
	if want := []string{"/one/ one again", "/two/ two"}; !slices.Equal(got, want) {
		t.Errorf("links = %q, want %q", got, want)
	}
}

// The site serves a page at every spelling of its address that redirects.PagePath
// reads as the same, so a link with such a spelling leads there too.
func TestReferencesByEscapedAddress(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := redirects.NewStore(f.pool, &testdb.Notifier{}).Create(t.Context(), redirects.Input{SourcePath: "/moved/", Target: "/blog/t%61rget/", Status: 301}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := redirects.NewStore(f.pool, &testdb.Notifier{}).Create(t.Context(), redirects.Input{SourcePath: "/moved-twice/", Target: "/blog//../target/", Status: 301}, nil); err != nil {
		t.Fatal(err)
	}
	var want []uuid.UUID
	for i, href := range []string{"/blog/%74arget/", "/%62log/target", "https://site.test/blog/targe%74/", "/blog/./target/", "/blog/x/%2E%2E/target/", "/moved/",
		"/blog//../target/", "https://site.test/blog//%2E./target/", "/moved-twice/",
		// ".." takes back a whole segment before runs of slashes are joined,
		// also when that segment is an escaped slash, and a browser reads a
		// backslash as a slash before it resolves "..".
		"/blog/%2F/../target/", "https://site.test/blog/%5c/%2E%2e/target/", `/blog/\/../target/`, `/blog\x/..//target/`,
		// The front door sends a visitor of this one to "/blog/../target/".
		"/x/%2F../blog/y/../target/"} {
		e := f.create(t, linking(fmt.Sprintf("spelled-%d", i), linkText(href)))
		want = append(want, e.ID)
		if got := f.links(t, e.ID).Data[0]; got.State != "published" || got.EntryID == nil || *got.EntryID != target.ID {
			t.Errorf("link %s = %+v, want the target", href, got)
		}
	}
	// An escaped reserved character is another address.
	f.create(t, linking("reserved", linkText("/blog/target%3F/")))
	// The front door sends a visitor of this one to "/target/".
	f.create(t, linking("glued", linkText("/blog/%2F../target/")))
	f.wantFrom(t, "target", target.ID, want...)
}

// queryLog keeps the first argument of every query that unnests addresses, and
// counts the bytes of text in the arguments of all queries.
type queryLog struct {
	paths [][]string
	bytes int
}

func (l *queryLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	for _, arg := range q.Args {
		if list, ok := arg.([]string); ok {
			l.bytes += len(strings.Join(list, ""))
		}
	}
	if strings.Contains(q.SQL, "AS r (path, type, lang, slug)") {
		if paths, ok := q.Args[0].([]string); ok {
			l.paths = append(l.paths, paths)
		}
	}
	return ctx
}

func (l *queryLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A query under a time limit goes out in a batch.
func (l *queryLog) TraceBatchStart(ctx context.Context, conn *pgx.Conn, b pgx.TraceBatchStartData) context.Context {
	for _, q := range b.Batch.QueuedQueries {
		l.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: q.SQL, Args: q.Arguments})
	}
	return ctx
}

func (l *queryLog) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (l *queryLog) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// logQueries makes f use a pool that logs its look-ups of addresses.
func (f *linksFixture) logQueries(t *testing.T) *queryLog {
	t.Helper()
	log := &queryLog{}
	config := f.pool.Config()
	config.ConnConfig.Tracer = log
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f.Store = content.NewStore(pool, &testdb.Notifier{})
	return log
}

// However many links a redirect leads to one address, its entry is looked up once.
func TestRedirectTargetIsLookedUpOnce(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := redirects.NewStore(f.pool, &testdb.Notifier{}).Create(t.Context(), redirects.Input{SourcePath: "/old/*", Target: "/blog/target/", Status: 301}, nil); err != nil {
		t.Fatal(err)
	}
	f.linkingPosts(t, 1, 50, "/old/")
	log := f.logQueries(t)
	if got := f.references(t, target.ID, f.reader).Total; got != 1 {
		t.Fatalf("references = %d, want 1", got)
	}
	// The last query is the one for the targets of the redirects.
	if last := log.paths[len(log.paths)-1]; !slices.Equal(last, []string{"/blog/target/"}) {
		t.Errorf("looked up %d paths for one target: %q", len(last), last[:min(len(last), 3)])
	}
}

// Spellings of one address are looked up together.
func TestSpellingsOfOneAddressAreLookedUpOnce(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	hrefs := []string{"/blog/%74arget/", "/blog//../target/"}
	for i := range 50 {
		hrefs = append(hrefs, fmt.Sprintf("/blog/a%d/../target/", i))
	}
	e := f.create(t, linking("spellings", linkText(hrefs...)))
	log := f.logQueries(t)
	f.wantFrom(t, "target", target.ID, e.ID)
	if len(log.paths) == 0 {
		t.Fatal("no look-up was logged")
	}
	for _, paths := range log.paths {
		if !slices.Equal(paths, []string{"/blog/target/"}) {
			t.Errorf("looked up %d paths for one address: %q", len(paths), paths[:min(len(paths), 3)])
		}
	}
}

// The addresses that lead to an entry are not sent back to PostgreSQL, which
// takes longer than reading them.
func TestReferencesSendNoAddressBack(t *testing.T) {
	sent := func(links int) int {
		f := newLinksFixture(t)
		target, _ := publishedEntry(t, f.Store, f.editor, "target")
		var hrefs []string
		for i := range links {
			hrefs = append(hrefs, fmt.Sprintf("/blog/a%d/../target/", i))
		}
		e := f.create(t, linking("links", linkText(hrefs...)))
		log := f.logQueries(t)
		f.wantFrom(t, "target", target.ID, e.ID)
		return log.bytes
	}
	if few, many := sent(10), sent(1000); few == 0 || many != few {
		t.Errorf("the queries were sent %d bytes of text for 10 links and %d for 1000, want the same", few, many)
	}
}

// After an import, PostgreSQL can still expect the few entries a site had before
// it. That must not make it look for the links again for each entry.
func TestReferencesWithOldStatistics(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := f.pool.Exec(t.Context(), `ANALYZE entries; ANALYZE entry_links`); err != nil {
		t.Fatal(err)
	}
	f.linkingPosts(t, 10000, 1, "/other/")
	source := f.create(t, linking("source", linkText("/blog/target/")))
	f.wantFrom(t, "target", target.ID, source.ID)
}

// One rule can lead some of the pages it matches to an entry and not others.
func TestReferencesThroughARuleForMissingPages(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	other, _ := publishedEntry(t, f.Store, f.editor, "other")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status, only_when_missing) VALUES (gen_random_uuid(), '/blog/:slug/', '/blog/target/', 301, true)`); err != nil {
		t.Fatal(err)
	}
	toOther := f.create(t, linking("to-other", linkText("/blog/other/")))
	var missing []uuid.UUID
	for _, slug := range []string{"gone", "lost"} {
		missing = append(missing, f.create(t, linking("to-"+slug, linkText("/blog/"+slug+"/"))).ID)
	}
	f.wantFrom(t, "target", target.ID, missing...)
	f.wantFrom(t, "other", other.ID, toOther.ID)
}

// Addresses can be longer than an index row, and the index covers the whole of
// each.
func TestReferencesByLongAddresses(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		SELECT gen_random_uuid(), 'post', 'long-' || n, 'en', gen_random_uuid(), 'published', 'Old', (SELECT jsonb_agg(jsonb_build_object('_type', 'button', 'text', 'Go',
			'href', '/blog/' || repeat('y', 520) || n || '-' || i || '/../target/')) FROM generate_series(1, 3300) i)
		FROM generate_series(1, 2) n`); err != nil {
		t.Fatal(err)
	}
	// Beside many ordinary links, with the statistics of a live database,
	// PostgreSQL picks other plans.
	f.linkingPosts(t, 800, 100, "/other/")
	if _, err := f.pool.Exec(t.Context(), `ANALYZE entry_links; ANALYZE entries`); err != nil {
		t.Fatal(err)
	}
	e, err := f.Get(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	start := time.Now()
	page, err := f.EntryReferences(ctx, e, f.reader, 50, 0)
	if err != nil {
		t.Fatalf("references after %s: %v", time.Since(start).Round(time.Millisecond), err)
	}
	t.Logf("took %s", time.Since(start).Round(time.Millisecond))
	if page.Total != 2 {
		t.Errorf("references = %d, want 2", page.Total)
	}
}

// Two addresses can have one md5, so the references compare whole addresses.
// An md5 that is the same for every address stands in for such a pair.
func TestReferencesByAddressesWithOneMD5(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	other, _ := publishedEntry(t, f.Store, f.editor, "other")
	if _, err := f.pool.Exec(t.Context(), `CREATE SCHEMA one_md5; CREATE FUNCTION one_md5.md5(text) RETURNS text LANGUAGE sql IMMUTABLE STRICT AS $$ SELECT 'same' $$`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.WithoutCancel(t.Context()), `DROP SCHEMA one_md5 CASCADE`); err != nil {
			t.Error(err)
		}
	})
	var want []uuid.UUID
	for i, href := range []string{"/blog/target/", "/blog/x/../target/", "https://site.test/blog/target"} {
		want = append(want, f.create(t, linking(fmt.Sprintf("same-%d", i), linkText(href))).ID)
	}
	elsewhere := f.create(t, linking("elsewhere", linkText("/blog/other/")))
	f.Store = content.NewStore(testdb.OpenWithParam(t, f.pool, "search_path", "one_md5,pg_catalog,public"), &testdb.Notifier{})
	f.wantFrom(t, "target", target.ID, want...)
	f.wantFrom(t, "other", other.ID, elsewhere.ID)
}

func TestAPathOverTheLimitLeadsToNoEntry(t *testing.T) {
	f := newLinksFixture(t)
	post := model.Type{Key: "post", Label: "post", Singular: "post", Plural: "posts", Icon: "box", URLPattern: "/blog/{slug}", ListColumns: []string{"title"}, Fields: []model.Field{model.URL("page")}}
	m, err := model.New(post)
	if err != nil {
		t.Fatal(err)
	}
	f.Store = content.NewStore(f.pool, &testdb.Notifier{}).WithModel(m)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES (gen_random_uuid(), '/old/*', '/blog/target/', 301)`); err != nil {
		t.Fatal(err)
	}
	// path has the given number of characters.
	path := func(chars int, start, letter, end string) string {
		return start + strings.Repeat(letter, chars-utf8.RuneCountInString(start+end)) + end
	}
	const up = "/../target/"
	for _, tc := range []struct{ name, href, state string }{
		{"at the limit", path(2048, "/blog/", "a", up), "published"},
		{"over it", path(2049, "/blog/", "a", up), "no_entry"},
		{"far over it", path(9000, "/blog/", "a", up), "no_entry"},
		{"at the limit with the host", linkSiteURL + path(2048, "/blog/", "a", up), "published"},
		{"over it with the host", linkSiteURL + path(2049, "/blog/", "a", up), "no_entry"},
		{"more bytes than characters", linkSiteURL + path(2048, "/blog/", "\u05e9", up), "published"},
		{"a long query", "/blog/target/?q=" + strings.Repeat("a", 3000), "published"},
		{"a redirect at the limit", path(2048, "/old/", "a", "/"), "published"},
		{"a redirect over it", path(2049, "/old/", "a", "/"), "no_entry"},
		{"another site", "https://other.test" + path(2049, "/blog/", "a", up), "external"},
		{"slashes that join", linkSiteURL + "/blog" + strings.Repeat("/", 3000) + "target/", "published"},
		{"slashes at the start that join", linkSiteURL + strings.Repeat("/", 3000) + "blog/target/", "published"},
		{"escaped slashes that join", linkSiteURL + "/blog" + strings.Repeat("%2F", 700) + "target/", "published"},
		{"slashes that stay before a \"..\"", linkSiteURL + "/blog" + strings.Repeat("/", 3000) + "x/../target/", "no_entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []uuid.UUID
			inBody := f.create(t, validInput("body", "en"))
			body := linking("body", linkText(tc.href)).Body
			if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET body = $2::jsonb WHERE id = $1`, inBody.ID, body); err != nil {
				t.Fatalf("store the legacy body link: %v", err)
			}
			sources := []content.Entry{inBody}
			if strings.HasPrefix(tc.href, "https:") {
				in := validInput("field", "en")
				inField := f.create(t, in)
				in.Fields = json.RawMessage(fmt.Sprintf(`{"page":%q}`, tc.href))
				if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, inField.ID, in.Fields); err != nil {
					t.Fatalf("store the legacy field link: %v", err)
				}
				sources = append(sources, inField)
			}
			for _, e := range sources {
				page := f.links(t, e.ID)
				if len(page.Data) != 1 {
					t.Fatalf("links = %+v, want one", page)
				}
				got := page.Data[0]
				if got.State != tc.state || got.Href != tc.href || (got.EntryID != nil) != (tc.state == "published") || (got.Path != "") != (tc.state == "published") {
					t.Errorf("link in %q reads %s to %q with %d characters of %d, want %s", got.Field, got.State, got.Path, len(got.Href), len(tc.href), tc.state)
				}
				if tc.state == "published" {
					want = append(want, e.ID)
				}
			}
			f.wantFrom(t, "target", target.ID, want...)
			for _, e := range sources {
				if _, err := f.Delete(t.Context(), e.ID, f.editor); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestReferencesHaveATimeLimit(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	e, err := f.Get(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	// Only the query that finds the references reads the menus.
	if _, err := tx.Exec(t.Context(), `LOCK TABLE menus IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*content.ListTimeout)
	defer cancel()
	if _, err := f.EntryReferences(ctx, e, f.reader, 50, 0); !errors.Is(err, db.ErrTimeout) {
		t.Errorf("references under a held lock: %v, want db.ErrTimeout", err)
	}
}

func TestReferencesTimeLimitCoversTheAddresses(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	e, err := f.Get(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	// The addresses are read with the redirects, before the references.
	if _, err := tx.Exec(t.Context(), `LOCK TABLE redirects IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*content.ListTimeout)
	defer cancel()
	if _, err := f.EntryReferences(ctx, e, f.reader, 50, 0); !errors.Is(err, db.ErrTimeout) {
		t.Errorf("references under a held lock: %v, want db.ErrTimeout", err)
	}
}

// Every mark keeps 300 characters of text, and the pieces past those are not
// gathered for it.
func TestLinkTextOfOneMarkStopsAt300Characters(t *testing.T) {
	f := newLinksFixture(t)
	a, b := strings.Repeat("a", 200), strings.Repeat("b", 200)
	var marks, defs []string
	for i := range 1500 {
		marks = append(marks, fmt.Sprintf(`"%d"`, i))
		defs = append(defs, fmt.Sprintf(`{"_key":"%d","_type":"link","href":"/a/"}`, i))
	}
	var spans []string
	for _, text := range append([]string{a, "", b}, slices.Repeat([]string{strings.Repeat("c", 300)}, 100)...) {
		spans = append(spans, fmt.Sprintf(`{"_type":"span","text":%q,"marks":[%s]}`, text, strings.Join(marks, ",")))
	}
	f.Store = content.NewStore(testdb.OpenWithParam(t, f.pool, "temp_file_limit", "24MB"), &testdb.Notifier{})
	e := f.create(t, linking("many-marks", `{"_type":"block","children":[`+strings.Join(spans, ",")+`],"markDefs":[`+strings.Join(defs, ",")+`]}`))
	page := f.links(t, e.ID)
	if want := a + b[:100]; page.Total != 1500 || page.Data[0].Text != want {
		t.Errorf("links = %d, the first with text %q, want 1500 with %q", page.Total, page.Data[0].Text, want)
	}
}
