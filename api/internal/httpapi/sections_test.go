package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestPublicBodySections(t *testing.T) {
	site, err := url.Parse("https://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	body := `[{"_type":"block","children":[{"_type":"span","text":"Kept"}]},` +
		`{"_type":"sectionHero","schemaVersion":1,"heading":"Shown","image":{"src":"/media/a.png","alt":"","width":1,"height":1}},` +
		`{"_type":"sectionCta","heading":"Off","button":{"text":"Go","href":"/go/"},"settings":{"hidden":true}},` +
		`{"_type":"sectionColumns","columns":[` +
		`{"blocks":[{"_type":"importedHtml","html":"<script>x</script>"},{"_type":"image","src":"/media/c.png","alt":"c","width":1,"height":1}]},` +
		`{"blocks":[{"_type":"block","children":[{"_type":"span","text":"t"}]}]}]},` +
		`{"_type":"sectionFaq","items":[{"question":"q","answer":[{"_type":"block","markDefs":[{"_key":"l","_type":"link","href":"javascript:alert(1)"}],"children":[{"_type":"span","text":"a","marks":["l"]}]}]}]}]`
	got := publicBody(json.RawMessage(body), site)
	want := `[{"_type":"block","children":[{"_type":"span","text":"Kept"}]},` +
		`{"_type":"sectionHero","schemaVersion":1,"heading":"Shown","image":{"src":"https://example.test/media/a.png","alt":"","width":1,"height":1}},` +
		`{"_type":"sectionColumns","columns":[` +
		`{"blocks":[{"_type":"image","src":"https://example.test/media/c.png","alt":"c","width":1,"height":1}]},` +
		`{"blocks":[{"_type":"block","children":[{"_type":"span","text":"t"}]}]}]},` +
		`{"_type":"sectionFaq","items":[{"question":"q","answer":[{"_type":"block","markDefs":[],"children":[{"_type":"span","text":"a","marks":[]}]}]}]}]`
	if !sameJSON(t, got, []byte(want)) {
		t.Errorf("publicBody = %s\nwant %s", got, want)
	}
}

func TestPublicBodyDropsUnsafeSectionLinks(t *testing.T) {
	site, _ := url.Parse("https://example.test/")
	body := `[{"_type":"sectionHero","heading":"H","buttons":[{"text":"Good","href":"/go/"},{"text":"Bad","href":"javascript:alert(1)"},{"text":"Backslash","href":"/a\\b/"},{"text":"None"}]},` +
		`{"_type":"sectionCta","heading":"Join","button":{"text":"Bad","href":"//evil.example"}},` +
		`{"_type":"sectionCards","buttons":[{"text":"Bad","href":"data:text/html,x"}],"cards":[{"title":"A","href":"javascript:alert(1)"},{"title":"B","href":"https://example.com/","buttons":[{"text":"Bad","href":"//evil.example"}]},{"title":"C","href":"https://example.com/a\\b"}]},` +
		`{"_type":"sectionLogos","logos":[{"alt":"L","href":"javascript:alert(1)"},{"alt":"M","href":"/m/"}]}]`
	want := `[{"_type":"sectionHero","heading":"H","buttons":[{"text":"Good","href":"/go/"}]},` +
		`{"_type":"sectionCta","heading":"Join"},` +
		`{"_type":"sectionCards","buttons":[],"cards":[{"title":"A"},{"title":"B","href":"https://example.com/","buttons":[]},{"title":"C"}]},` +
		`{"_type":"sectionLogos","logos":[{"alt":"L"},{"alt":"M","href":"/m/"}]}]`
	if got := publicBody(json.RawMessage(body), site); !sameJSON(t, got, []byte(want)) {
		t.Errorf("publicBody = %s\nwant %s", got, want)
	}
}

// A body stored before a save counted every use of an address.
func TestPublicBodyDropsLinksASaveRefuses(t *testing.T) {
	site, _ := url.Parse("https://example.test/")
	address := "/" + strings.Repeat("a", 10<<10-1)
	const most = content.MaxBodyBytes / (10 << 10)
	linked := func(uses int) string {
		return `{"_type":"block","markDefs":[{"_type":"link","_key":"l","href":"` + address + `"},{"_type":"link","_key":"s","href":"/b"}],"children":[` +
			strings.Repeat(`{"_type":"span","text":"x","marks":["strong","l"]},`, uses) + `{"_type":"span","text":"end","marks":["s"]}]}`
	}
	fits := "[" + linked(most) + "]"
	if got := publicBody(json.RawMessage(fits), site); string(got) != fits {
		t.Error("a body that a save accepts was changed")
	}
	got := string(publicBody(json.RawMessage("["+linked(most-2)+`,{"_type":"sectionFaq","items":[{"question":"q","answer":[`+linked(5)+"]}]}]"), site))
	if uses := strings.Count(got, `"strong","l"`); uses != most {
		t.Errorf("%d texts keep the long link, want %d", uses, most)
	}
	if texts, short := strings.Count(got, `"text":"x"`), strings.Count(got, `"marks":["s"]`); texts != most+3 || short != 2 {
		t.Errorf("%d texts and %d short links are left, want %d and 2", texts, short, most+3)
	}
}

func TestPublicBodyKeepsOnlyLibraryPlaceholders(t *testing.T) {
	site, _ := url.Parse("https://example.test/")
	image := func(blurhash string) string {
		return `"src":"https://example.test/media/a.png","alt":"a","dominant_color":"#ff0000"` + blurhash
	}
	body := func(blurhash string) string {
		img := image(blurhash)
		return `[{"_type":"image",` + img + `},{"_type":"gallery","images":[{` + img + `}]},` +
			`{"_type":"sectionHero","heading":"H","image":{` + img + `}},{"_type":"sectionQuote","quote":"Q","photo":{` + img + `}},` +
			`{"_type":"sectionCards","cards":[{"title":"A","image":{` + img + `}}]},{"_type":"sectionLogos","logos":[{` + img + `}]},` +
			`{"_type":"sectionColumns","columns":[{"blocks":[{"_type":"image",` + img + `}]}]}]`
	}
	fromLibrary := body(`,"blurhash":"LATI:j|cfQ|c|co1fQo1fQfQfQfQ"`)
	if got := publicBody(json.RawMessage(fromLibrary), site); string(got) != fromLibrary {
		t.Errorf("a body with the library's placeholders was changed: %s", got)
	}
	for _, other := range []string{`"KATI:j|cfQ|c|co1fQo1fQ"`, `"LATI:j"`, `""`, `28`, `null`, `["L"]`} {
		if got := publicBody(json.RawMessage(body(`,"blurhash":`+other)), site); !sameJSON(t, got, []byte(body(""))) {
			t.Errorf("blurhash %s: publicBody = %s, want the images without it", other, got)
		}
	}
}

func TestPublicBodyDropsHiddenUnknownSection(t *testing.T) {
	site, _ := url.Parse("https://example.test/")
	body := `[{"_type":"sectionFuture","heading":"Secret","settings":{"hidden":true}},` +
		`{"_type":"sectionFuture","heading":"Shown"}]`
	got := publicBody(json.RawMessage(body), site)
	if !sameJSON(t, got, []byte(`[{"_type":"sectionFuture","heading":"Shown"}]`)) {
		t.Errorf("publicBody = %s, want the hidden unknown section dropped", got)
	}
}

// sameJSON reports whether a and b hold the same JSON value; jsonb does not
// keep key order.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("decode %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return reflect.DeepEqual(x, y)
}

func TestEntrySectionsThroughAdminAPI(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	lang := publicAPILanguage(t, pool)
	word := searchWord()
	hiddenWord := searchWord()
	slug := "sections-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": lang, "title": "Landing"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	id := decodeData[content.Entry](t, raw).ID
	path := "/api/v1/admin/entries/" + id.String()
	save := func(body string) (int, []byte) {
		t.Helper()
		return putEntry(t, app, pool, id, editor, map[string]any{
			"type": "page", "slug": slug, "lang": lang, "title": "Landing", "body": json.RawMessage(body),
		})
	}
	bodyOf := func(raw []byte) json.RawMessage {
		t.Helper()
		return decodeData[content.Entry](t, raw).Body
	}

	// 1 and 4: a hero with a label and an image, and a section with a future version and
	// a field this version does not know, come back as sent.
	first := `[{"_type":"sectionHero","_key":"h1","label":"Why Sill","heading":"Welcome","image":{"src":"/media/hero.png","alt":"Hero","width":1200,"height":600},"collapsed":true,"settings":{"background":"dark","anchorId":"top"}},` +
		`{"_type":"sectionQuote","_key":"q1","schemaVersion":99,"quote":"Future","attribution":{"org":"Acme"}},` +
		`{"_type":"sectionCards","_key":"c1","intro":"Intro","buttons":[{"text":"Go","href":"/go/"}],"cards":[{"title":"A","href":"/a/","linkLabel":"See A","badge":"New"},{"title":"B"}]},` +
		`{"_type":"sectionColumns","_key":"l1","columns":[{"blocks":[{"_type":"block","listItem":"bullet","itemKind":"caveat","children":[{"_type":"span","text":"Slow"}]},{"_type":"block","itemKind":"star","children":[]},{"_type":"block","itemKind":7,"children":[]}]},{"blocks":[]}]},` +
		`{"_type":"sectionFaq","_key":"f1","intro":"Intro","buttons":[],"items":[{"question":"First question?","badge":"Default","answer":[{"_type":"block","children":[{"_type":"span","text":"Yes"}]}]}]}]`
	status, raw = save(first)
	if status != http.StatusOK || !sameJSON(t, bodyOf(raw), []byte(first)) {
		t.Fatalf("save sections: %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, path, editor, nil)
	if status != http.StatusOK || !sameJSON(t, bodyOf(raw), []byte(first)) {
		t.Fatalf("GET after save: %d %s", status, raw)
	}

	// 2 and 3: four columns, and a section inside a column, are refused.
	col := `{"blocks":[{"_type":"block","children":[{"_type":"span","text":"c"}]}]}`
	for name, tc := range map[string]struct{ body, path string }{
		"four columns":     {`[{"_type":"sectionColumns","columns":[` + col + `,` + col + `,` + col + `,` + col + `]}]`, "body[0].columns"},
		"nested hero":      {`[{"_type":"sectionColumns","columns":[` + col + `,{"blocks":[{"_type":"sectionHero","heading":"H"}]}]}]`, "body[0].columns[1].blocks[0]._type"},
		"long command":     {`[{"_type":"sectionInstall","commands":[{"command":"` + strings.Repeat("x", content.MaxInstallCommand+1) + `"}]}]`, "body[0].commands[0].command"},
		"two-line command": {`[{"_type":"sectionInstall","commands":[{"label":"A","command":"a"},{"command":"a\nb"}]}]`, "body[0].commands[1].command"},
		"long label":       {`[{"_type":"sectionQuote","quote":"q","label":"` + strings.Repeat("x", content.MaxSectionLabel+1) + `"}]`, "body[0].label"},
		"intro not text":   {`[{"_type":"sectionCards","intro":1,"cards":[{"title":"A"},{"title":"B"}]}]`, "body[0].intro"},
		"faq button link":  {`[{"_type":"sectionFaq","buttons":[{"text":"Go","href":"javascript:x"}],"items":[{"question":"q","answer":[{"_type":"block"}]}]}]`, "body[0].buttons[0].href"},
		"long badge":       {`[{"_type":"sectionCards","cards":[{"title":"A"},{"title":"B","badge":"` + strings.Repeat("x", 31) + `"}]}]`, "body[0].cards[1].badge"},
		"long link label":  {`[{"_type":"sectionCards","cards":[{"title":"A","linkLabel":"` + strings.Repeat("x", 81) + `"},{"title":"B"}]}]`, "body[0].cards[0].linkLabel"},
		"six commands":     {`[{"_type":"sectionInstall","commands":[` + strings.TrimSuffix(strings.Repeat(`{"command":"x"},`, 6), ",") + `]}]`, "body[0].commands"},
		// #751: seven comparison columns, a 121-character cell, an unknown cell value.
		"seven comparison columns": {`[{"_type":"sectionComparison","heading":"H","columns":[` + strings.TrimSuffix(strings.Repeat(`{"heading":"C"},`, 7), ",") + `]}]`, "body[0].columns"},
		"long comparison cell":     {`[{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"yes"},{"value":"text","text":"` + strings.Repeat("x", 121) + `"}]}]}]`, "body[0].rows[0].cells[1].text"},
		"unknown comparison value": {`[{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"maybe"},{"value":"no"}]}]}]`, "body[0].rows[0].cells[0].value"},
	} {
		status, raw := save(tc.body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"path":"`+tc.path+`"`) {
			t.Errorf("%s: %d %s, want 422 at %s", name, status, raw, tc.path)
		}
	}

	// 6: a word only inside a card's text finds the published entry; a word
	// only in a section hidden on the site does not.
	second := `[{"_type":"sectionCards","cards":[{"title":"One","text":"cards mention ` + word + `"},{"title":"Two"}]},` +
		`{"_type":"sectionCta","heading":"` + hiddenWord + `","button":{"text":"Go","href":"/go/"},"settings":{"hidden":true}}]`
	if status, raw := save(second); status != http.StatusOK {
		t.Fatalf("save cards: %d %s", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, path+"/status", editor, map[string]any{"status": "published"}); status != http.StatusOK {
		t.Fatalf("publish: %d %s", status, raw)
	}
	search := func(q string) []string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, searchRequest(t, lang, q, ""), "", nil)
		if status != http.StatusOK {
			t.Fatalf("search %s: %d %s", q, status, raw)
		}
		var got searchResponse
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, hit := range got.Data {
			slugs = append(slugs, hit.Slug)
		}
		return slugs
	}
	if got := search(word); len(got) != 1 || got[0] != slug {
		t.Errorf("search card word = %v, want [%s]", got, slug)
	}
	if got := search(hiddenWord); len(got) != 0 {
		t.Errorf("search hidden section word = %v, want none", got)
	}

	// Visitors get the visible sections as stored; the hidden one stays in
	// the editor only.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/page/"+lang+"/"+slug, "", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"_type":"sectionCards"`) || !strings.Contains(string(raw), word) || strings.Contains(string(raw), hiddenWord) {
		t.Errorf("public entry: %d %s, want the cards and not the hidden section", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, path, editor, nil); status != http.StatusOK || !strings.Contains(string(raw), hiddenWord) {
		t.Errorf("editor entry: %d %s, want the hidden section", status, raw)
	}

	// 5: restoring the revision saved with the FAQ brings its sections back.
	status, raw = apiRequest(t, app, http.MethodGet, path+"/revisions", editor, nil)
	if status != http.StatusOK {
		t.Fatalf("list revisions: %d %s", status, raw)
	}
	var revisions struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &revisions); err != nil {
		t.Fatal(err)
	}
	var restored bool
	for _, rev := range revisions.Data {
		status, raw := apiRequest(t, app, http.MethodGet, path+"/revisions/"+rev.ID.String(), editor, nil)
		if status != http.StatusOK {
			t.Fatalf("get revision: %d %s", status, raw)
		}
		if !strings.Contains(string(raw), "First question?") {
			continue
		}
		status, raw = apiRequest(t, app, http.MethodPost, path+"/revisions/"+rev.ID.String()+"/restore", editor, nil)
		if status != http.StatusOK || !sameJSON(t, bodyOf(raw), []byte(first)) {
			t.Fatalf("restore: %d %s", status, raw)
		}
		restored = true
		break
	}
	if !restored {
		t.Fatalf("no revision holds the FAQ: %s", raw)
	}
}

// Bodies without sections index the same text as before migration 00110, so
// their stored search vectors stay current.
func TestEntryPlainTextUnchangedWithoutSections(t *testing.T) {
	_, pool := testApp(t)
	for _, body := range []string{
		`[]`,
		`{"children":[{"text":"object body"}]}`,
		`[{"_type":"block","children":[{"text":"one"},{"text":2},{"text":"two"}]},{"_type":"image","src":"/media/a.png"},{"_type":"button","text":"Go","href":"/"},{"_type":"block","children":[{"text":"three"}]}]`,
	} {
		var got, want string
		if err := pool.QueryRow(t.Context(), `SELECT entry_plain_text($1::jsonb),
				(SELECT coalesce(string_agg(span #>> '{}', ' '), '')
				FROM jsonb_path_query($1::jsonb, 'lax $[*].children[*].text ? (@.type() == "string")') AS span)`, body).Scan(&got, &want); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("entry_plain_text(%s) = %q, want %q", body, got, want)
		}
	}
	var got string
	body := `[{"_type":"sectionColumns","columns":[{"blocks":[{"_type":"block","children":[{"text":"left"}]}]},{"blocks":[{"_type":"block","children":[{"text":"right"}]}]}]},` +
		`{"_type":"sectionFaq","heading":"FAQ","items":[{"question":"Why?","answer":[{"_type":"block","children":[{"text":"Because"}]}]}]},` +
		`{"_type":"sectionLogos","logos":[{"src":"/media/l.png","alt":"Acme","width":1,"height":1}]}]`
	if err := pool.QueryRow(t.Context(), `SELECT entry_plain_text($1::jsonb)`, body).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "left right FAQ Why? Because"; got != want {
		t.Errorf("entry_plain_text(sections) = %q, want %q", got, want)
	}
}

// A hidden section's legacy children path, a field its type does not define
// and a second FAQ item must each behave: hidden and unknown text never reach
// search, and FAQ items read whole in item order.
func TestEntryPlainTextPerSectionType(t *testing.T) {
	_, pool := testApp(t)
	for _, tc := range []struct{ name, body, want string }{
		{"hidden children", `[{"_type":"sectionCta","heading":"Shown","settings":{"hidden":true},"children":[{"text":"leak"}]},{"_type":"block","children":[{"text":"plain"}]}]`, "plain"},
		{"hidden children of a type not indexed", `[{"_type":"sectionInstall","settings":{"hidden":true},"children":[{"text":"leak"}]},{"_type":"sectionFuture","children":[{"text":"leak"}]},{"_type":"block","children":[{"text":"plain"}]}]`, "plain"},
		{"visible section ignores children", `[{"_type":"sectionCta","heading":"Shown","children":[{"text":"leak"}]}]`, "Shown"},
		{"unknown field", `[{"_type":"sectionHero","heading":"H","text":"future","quote":"q","cards":[{"title":"t"}]}]`, "H"},
		{"faq order", `[{"_type":"sectionFaq","items":[{"question":"Q1","answer":[{"_type":"block","children":[{"text":"A1"}]}]},{"question":"Q2","answer":[{"_type":"block","children":[{"text":"A2"}]}]}]}]`, "Q1 A1 Q2 A2"},
		{"cards order", `[{"_type":"sectionCards","heading":"H","cards":[{"title":"T1","text":"X1"},{"title":"T2","text":"X2"}]}]`, "H T1 X1 T2 X2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if err := pool.QueryRow(t.Context(), `SELECT entry_plain_text($1::jsonb)`, tc.body).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("entry_plain_text = %q, want %q", got, tc.want)
			}
		})
	}
}

// A body stored before the block limits still loads; only saving one over a
// limit is refused, with a 422 that names the body.
func TestEntryBodyOverLimitLoadsButCannotBeSaved(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	lang := publicAPILanguage(t, pool)
	slug := "limits-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
		map[string]any{"type": "page", "slug": slug, "lang": lang, "title": "Long"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	id := decodeData[content.Entry](t, raw).ID
	over := `[` + strings.TrimSuffix(strings.Repeat(`{"_type":"divider"},`, content.MaxBodyBlocks+1), ",") + `]`
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET body = $2 WHERE id = $1`, id, over); err != nil {
		t.Fatal(err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+id.String(), editor, nil)
	if status != http.StatusOK {
		t.Fatalf("GET stored over-limit body: %d %s", status, raw)
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(decodeData[content.Entry](t, raw).Body, &blocks); err != nil || len(blocks) != content.MaxBodyBlocks+1 {
		t.Fatalf("GET body holds %d blocks (%v), want %d", len(blocks), err, content.MaxBodyBlocks+1)
	}
	status, raw = putEntry(t, app, pool, id, editor, map[string]any{
		"type": "page", "slug": slug, "lang": lang, "title": "Long", "body": json.RawMessage(over),
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"body"`) {
		t.Fatalf("save over-limit body: %d %s, want 422 naming body", status, raw)
	}
}
