package content_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func (f fieldsFixture) export(t *testing.T, id uuid.UUID) string {
	t.Helper()
	_, file, err := f.ExportMarkdown(t.Context(), id, f.editor)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return string(file)
}

func (f fieldsFixture) importFile(t *testing.T, file string) (content.Entry, []string) {
	t.Helper()
	e, notes, err := f.ImportMarkdown(t.Context(), "file.md", []byte(file), f.editor)
	if err != nil {
		t.Fatalf("import: %v\n%s", err, file)
	}
	return e, notes
}

func wantNotes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("notes = %q, want %d", got, len(want))
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("note %q does not say %q", got[i], want[i])
		}
	}
}

func TestMarkdownRoundTrip(t *testing.T) {
	f := newFieldsFixture(t)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, width, height)
		VALUES ($1, 'known.png', 'known.png', 'image/png', 1, '', 30, 20)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	in := validInput("a-post", "en")
	in.Title = `Title: "quoted" # שלום`
	excerpt := "Two\nlines"
	in.Excerpt = &excerpt
	closed := true
	in.CommentsClosed = &closed
	in.SEO = json.RawMessage(`{"title":"SEO title","description":"No: yes"}`)
	in.Body = json.RawMessage(`[
		{"_type":"block","_key":"m1","style":"h2","markDefs":[],"children":[{"_type":"span","_key":"m2","text":"Heading","marks":[]}]},
		{"_type":"block","_key":"m3","style":"normal","listItem":"bullet","level":1,"markDefs":[{"_type":"link","_key":"m4","href":"https://example.com/"}],
			"children":[{"_type":"span","_key":"m5","text":"link","marks":["m4"]}]},
		{"_type":"image","_key":"m6","src":"/media/known.png","alt":"Known","width":30,"height":20},
		{"_type":"image","_key":"m7","src":"/media/other.png","alt":"Other","width":7,"height":5},
		{"_type":"code","_key":"m8","language":"go","code":"x := 1"},
		{"_type":"sectionCta","_key":"m9","heading":"Try --> it","button":{"text":"Go","href":"/go/"}},
		{"_type":"divider","_key":"m10"},
		{"_type":"code","_key":"m11","code":"a\rb"}
	]`)
	src := f.create(t, in)
	file := f.export(t, src.ID)
	want := `---
title: 'Title: "quoted" # שלום'
slug: a-post
lang: en
type: post
excerpt: |-
  Two
  lines
comments_closed: true
seo:
  title: SEO title
  description: 'No: yes'
---

## Heading

- [link](https://example.com/)

![Known](/media/known.png)

![Other](/media/other.png "7x5")

` + "```go\nx := 1\n```" + `

<!-- sill:block {"_key": "m9", "_type": "sectionCta", "button": {"href": "/go/", "text": "Go"}, "heading": "Try -\u002d\u003e it"} -->

---

<!-- sill:block {"_key": "m11", "code": "a\rb", "_type": "code"} -->
`
	if squash := strings.NewReplacer(`": `, `":`, `, "`, `,"`); squash.Replace(file) != squash.Replace(want) {
		t.Errorf("file =\n%s\nwant\n%s", file, want)
	}

	for _, slug := range []string{"a-post-copy", "a-post-copy-2"} {
		e, notes := f.importFile(t, file)
		wantNotes(t, notes)
		if e.Slug != slug || e.Status != "draft" || e.Title != src.Title || e.Excerpt != excerpt || !e.CommentsClosed || e.AuthorID == nil || *e.AuthorID != f.editor.ID || e.TranslationGroup == src.TranslationGroup {
			t.Errorf("imported %+v, want a draft %s of the editor with comments closed", e, slug)
		}
		var seo map[string]string
		if err := json.Unmarshal(e.SEO, &seo); err != nil || seo["title"] != "SEO title" || seo["description"] != "No: yes" {
			t.Errorf("seo = %s", e.SEO)
		}
		// The keys are new, except in a block that came as JSON.
		if got, want := withoutKeys(t, e.Body, "sectionCta"), withoutKeys(t, src.Body, "sectionCta"); got != want {
			t.Errorf("body = %s\nwant   %s", got, want)
		}
	}
	if n := len(f.notify.Calls()); n != 0 {
		t.Errorf("importing a draft queued %d deploys", n)
	}
}

// withoutKeys is body with each _key outside blocks of type kept replaced by
// its place, so that bodies differ only in what the keys join.
func withoutKeys(t *testing.T, body json.RawMessage, kept string) string {
	t.Helper()
	var blocks []map[string]any
	if err := json.Unmarshal(body, &blocks); err != nil {
		t.Fatal(err)
	}
	for _, b := range blocks {
		if b["_type"] == kept {
			continue
		}
		delete(b, "_key")
		defs, _ := b["markDefs"].([]any)
		names := map[string]string{}
		for _, raw := range defs {
			def := raw.(map[string]any)
			names[def["_key"].(string)] = "link:" + def["href"].(string)
			delete(def, "_key")
		}
		children, _ := b["children"].([]any)
		for _, raw := range children {
			child := raw.(map[string]any)
			delete(child, "_key")
			marks, _ := child["marks"].([]any)
			for i, m := range marks {
				if name := names[m.(string)]; name != "" {
					marks[i] = name
				}
			}
		}
	}
	out, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestMarkdownCarriesFields(t *testing.T) {
	f := newFieldsFixture(t)
	src := f.create(t, event("gig", "en", `{"venue":"no","starts_on":"2026-05-01","level":"high","code":"A-1","cost_center":"77"}`))
	file := f.export(t, src.ID)
	for _, want := range []string{"\nfields:\n", "  venue: ", "  cost_center: \"77\"\n", "admin_only_fields:\n  - cost_center\n"} {
		if !strings.Contains(file, want) {
			t.Errorf("no %q in\n%s", want, file)
		}
	}
	e, notes := f.importFile(t, file)
	wantFields(t, "copy", e.Fields, `{"venue":"no","starts_on":"2026-05-01","level":"high","cost_center":"77"}`)
	wantNotes(t, notes, "another entry has the same value")

	// Without quotes, YAML reads a date.
	e, _ = f.importFile(t, "---\ntitle: T\ntype: event\nfields: {venue: \"12\", starts_on: 2026-05-02}\n---\n")
	wantFields(t, "written by hand", e.Fields, `{"venue":"12","starts_on":"2026-05-02","level":"low"}`)
}

func TestImportMarkdownChecksFields(t *testing.T) {
	f := newFieldsFixture(t)
	open := f.declaring(t, model.Text("cost_center"))
	imports := func(f fieldsFixture, u *auth.User, fields string) error {
		_, _, err := f.ImportMarkdown(t.Context(), "a.md", []byte("---\ntitle: T\ntype: event\n"+fields+"---\n"), u)
		return err
	}
	wantRefused(t, "missing required field", imports(f, f.editor, ""), "fields.venue", "required")
	wantRefused(t, "unknown field", imports(f, f.editor, "fields: {venue: A, nope: 1}\n"), "fields.nope", "")
	wantRefused(t, "alias", imports(f, f.editor, "fields: {venue: &a A, code: *a}\n"), "fields", "alias")
	wantRefused(t, "admin-only value made public", imports(open, f.editor, "fields: {cost_center: \"77\"}\nadmin_only_fields: [cost_center]\n"), "fields.cost_center", "admin-only")
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true}}
	if writer.Has(auth.CapEntriesRead) {
		t.Fatal("the scoped user reads entries")
	}
	wantRefused(t, "admin-only value from a caller who may not read", imports(f, writer, "fields: {venue: A, cost_center: \"77\"}\n"), "fields.cost_center", "admin-only")
}

func TestImportMarkdownFile(t *testing.T) {
	f := newFieldsFixture(t)
	_, _, err := f.ImportMarkdown(t.Context(), "a.md", []byte("no front matter"), f.editor)
	wantRefused(t, "no front matter", err, "title", "")
	for name, tt := range map[string]struct{ file, field, message string }{
		"no title":               {"---\nslug: a\n---\n", "title", "title"},
		"empty title":            {"---\ntitle:\n---\n", "title", "title"},
		"title is a list":        {"---\ntitle: [a]\n---\n", "title", "text"},
		"bad YAML":               {"---\ntitle: a\nslug: [\n---\n", "file", "line"},
		"YAML list":              {"---\n- a\n---\n", "file", "YAML"},
		"front matter not ended": {"---\ntitle: a\n", "file", "closing"},
		"bad slug":               {"---\ntitle: a\nslug: ../etc\n---\n", "slug", ""},
		"unknown type":           {"---\ntitle: a\ntype: nope\n---\n", "type", ""},
		"unknown language":       {"---\ntitle: a\nlang: xx\n---\n", "lang", ""},
		"NUL":                    {"---\ntitle: a\n---\n\x00", "file", "UTF-8"},
		"Latin-1":                {"---\ntitle: caf\xe9\n---\n", "file", "UTF-8"},
		"comment without JSON":   {"---\ntitle: a\n---\n\nText\n\n<!-- sill:block {\"_type\": -->\n", "body", "line 7"},
		"comment with a script":  {"---\ntitle: a\n---\n<!-- sill:block {} --><script>x</script><!-- -->\n", "body", "line 4"},
		"block a save refuses":   {"---\ntitle: a\n---\n<!-- sill:block {\"_type\":\"button\",\"text\":\"a\",\"href\":\"javascript:x\"} -->\n", "body", "href"},
		"unknown block type":     {"---\ntitle: a\n---\n<!-- sill:block {\"_type\":\"nope\"} -->\n", "body", "nope"},
		"too much formatting":    {"---\ntitle: a\n---\n\n" + strings.Repeat("[a](", 5000), "body", "line 5"},
		"too many blocks":        {"---\ntitle: a\n---\n" + strings.Repeat("- a\n", 5000), "body", "at most"},
	} {
		_, _, err := f.ImportMarkdown(t.Context(), "a.md", []byte(tt.file), f.editor)
		t.Run(name, func(t *testing.T) { wantRefused(t, name, err, tt.field, tt.message) })
	}

	e, notes := f.importFile(t, "\ufeff---\r\ntitle: Crème & Co.\r\ndate: 2026-01-01\r\ntags: [a]\r\n---\r\n# One\r\n\r\ntwo\r\nthree\r\n")
	if e.Slug != "cr-me-co" || e.Lang != "en" || e.Type != "post" {
		t.Errorf("defaults = %s %s %s", e.Type, e.Lang, e.Slug)
	}
	wantNotes(t, notes, "date, tags")
	if want := `"text": "two three"`; !strings.Contains(string(e.Body), want) || !strings.Contains(string(e.Body), `"h2"`) {
		t.Errorf("body = %s", e.Body)
	}
	if e, _ := f.importFile(t, "---\ntitle: שלום\n---\n"); e.Slug != "file" {
		t.Errorf("slug from the file name = %q", e.Slug)
	}

	e, notes = f.importFile(t, "---\ntitle: Unsafe\n---\n[a](javascript:alert(1)) <b onclick=x>b</b> ![c](http://x.example/c.png) ![d](data:image/png;base64,x)\n\n<script>alert(2)</script>\n\n<!-- a remark -->\n\n![e](/media/none.png)\n")
	for _, bad := range []string{"javascript:", "onclick", "data:", "remark"} {
		if strings.Contains(string(e.Body), bad) {
			t.Errorf("the body has %q: %s", bad, e.Body)
		}
	}
	if n := content.ImportedHTMLCount(e.Body); n != 1 {
		t.Errorf("kept %d blocks of HTML, want 1: %s", n, e.Body)
	}
	wantNotes(t, notes, "3 images", "1 link", "1 piece of HTML", "1 HTML tag ")
}

func TestExportMarkdownZip(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	contributor := &auth.User{ID: testdb.User(t, f.pool, "contributor"), Role: auth.RoleContributor}
	own, err := f.Create(t.Context(), validInput("same", "en"), contributor)
	if err != nil {
		t.Fatal(err)
	}
	german := f.create(t, validInput("same", "de"))
	// The editor sees the working draft, so the file has it.
	live := f.publish(t, f.create(t, validInput("live", "en")))
	changed := validInput("live", "en")
	changed.Title = "Not live yet"
	f.save(t, live.ID, changed)
	unknown := uuid.New()

	files := func(ids []uuid.UUID, u *auth.User) (map[string]string, []uuid.UUID) {
		t.Helper()
		raw, skipped, err := f.ExportMarkdownZip(t.Context(), ids, u)
		if err != nil {
			t.Fatal(err)
		}
		r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, file := range r.File {
			opened, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(opened)
			if err != nil {
				t.Fatal(err)
			}
			out[file.Name] = string(content)
		}
		return out, skipped
	}
	got, skipped := files([]uuid.UUID{own.ID, german.ID, live.ID, own.ID}, f.editor)
	if len(got) != 3 || len(skipped) != 0 || got["same.md"] == "" || got["same-2.md"] == "" || !strings.Contains(got["live.md"], "title: Not live yet") {
		t.Errorf("editor got %q, skipped %v", got, skipped)
	}
	got, skipped = files([]uuid.UUID{german.ID, own.ID, unknown}, contributor)
	if len(got) != 2 || got["same.md"] == "" || !slices.Equal(skipped, []uuid.UUID{german.ID, unknown}) ||
		!strings.Contains(got["skipped.txt"], german.ID.String()) || !strings.Contains(got["skipped.txt"], unknown.String()) {
		t.Errorf("contributor got %q, skipped %v", got, skipped)
	}
	if _, _, err := f.ExportMarkdown(t.Context(), german.ID, contributor); !errors.Is(err, content.ErrForbidden) {
		t.Errorf("a contributor exporting another's entry: %v", err)
	}
	for _, ids := range [][]uuid.UUID{nil, make([]uuid.UUID, content.MaxBulkIDs+1)} {
		_, _, err := f.ExportMarkdownZip(t.Context(), ids, f.editor)
		wantRefused(t, "number of ids", err, "ids", "")
	}
}
