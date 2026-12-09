package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

// existingBlocks uses every block type, style, list kind, mark and markDef
// type that the web renderers, the Markdown renderer, the admin editor and the
// seeds already produce or read.
const existingBlocks = `[
	{"_type":"block","_key":"p","style":"normal","markDefs":[
		{"_type":"link","_key":"l1","href":"/about/"},
		{"_type":"internalLink","_key":"r1","reference":{"_ref":"abc"}},
		{"_type":"comment","_key":"c1"}],
	 "children":[{"_type":"span","_key":"s1","text":"Bold\nline","marks":["strong","em","code","underline","l1","r1","c1","highlight"]}]},
	{"_type":"block","style":"h2","children":[{"_type":"span","text":"H2"}]},
	{"_type":"block","children":[{"text":"Span without _type"}]},
	{"_type":"block","style":"constructor","children":[{"_type":"span","text":"Style the renderers do not know"}]},
	{"_type":"block","listItem":"dash","level":0,"children":[{"_type":"span","text":"Legacy list item"}]},
	{"_type":"block","style":"h3","children":[{"_type":"span","text":"H3"}]},
	{"_type":"block","style":"h4","children":[{"_type":"span","text":"H4"}]},
	{"_type":"block","style":"blockquote","children":[{"_type":"span","text":"Quote"}]},
	{"_type":"block","listItem":"bullet","level":1,"children":[{"_type":"span","text":"Bullet"}]},
	{"_type":"block","listItem":"number","level":2,"children":[{"_type":"span","text":"Number"}]},
	{"_type":"block"},
	{"_type":"block","children":[],"extra":{"kept":true}},
	{"_type":"image","_key":"i1","src":"/media/a.png","alt":"A","caption":"kept","width":10,"height":20},
	{"_type":"image","src":"/media/b.png","alt":"","decorative":true,"width":1,"height":1},
	{"_type":"code","_key":"c1","code":"fmt.Println(\"hi\")","language":"go"},
	{"_type":"codeBlock","language":"sh","children":[{"_type":"span","text":"echo hi"}]}
]`

func TestEntryPutRoundTripsExistingBlocks(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	bodies := map[string]json.RawMessage{"existing block types": json.RawMessage(existingBlocks)}

	raw, err := os.ReadFile("../../../admin/src/pt/fixtures/bodies.json")
	if err != nil {
		t.Fatalf("read admin fixtures: %v", err)
	}
	var fixtures map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	// This fixture holds an image block without src, which entry validation
	// has always rejected.
	delete(fixtures, "web portabletext.test: unknown block between text")
	for name, body := range fixtures {
		bodies["admin fixture "+name] = body
	}

	i := 0
	for name, body := range bodies {
		i++
		t.Run(name, func(t *testing.T) {
			slug := "roundtrip-" + strconv.Itoa(i) + "-" + uuid.NewString()[:8]
			status, created := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editor,
				map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Round trip"})
			if status != http.StatusCreated {
				t.Fatalf("create: %d %s", status, created)
			}
			path := "/api/v1/admin/entries/" + decodeData[content.Entry](t, created).ID.String()
			resp := putWithVersion(t, app, path, editor, `"1"`,
				map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Round trip", "body": body})
			if resp.status != http.StatusOK {
				t.Fatalf("PUT: %d %s", resp.status, resp.body)
			}
			status, got := apiRequest(t, app, http.MethodGet, path, editor, nil)
			if status != http.StatusOK {
				t.Fatalf("GET: %d %s", status, got)
			}
			var want, saved any
			if err := json.Unmarshal(body, &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(decodeData[content.Entry](t, got).Body, &saved); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(saved, want) {
				t.Fatalf("saved body = %v, want %v", saved, want)
			}
		})
	}
}
