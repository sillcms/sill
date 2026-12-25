package content

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBlockSchemas(t *testing.T) {
	img := `{"src":"/media/a.png","alt":"A","width":10,"height":20}`
	tests := []struct {
		name      string
		block     string
		wantPath  string
		wantType  string
		wantValid bool
	}{
		{"heading", `{"_type":"block","style":"h2","children":[{"_type":"span","text":"Title"}]}`, "", "", true},
		{"quote", `{"_type":"block","style":"blockquote","children":[]}`, "", "", true},
		{"unknown style", `{"_type":"block","style":"constructor"}`, "", "", true},
		{"style number", `{"_type":"block","style":7}`, "body[0].style", "block", false},
		{"unknown list kind", `{"_type":"block","listItem":"dash"}`, "", "", true},
		{"list kind object", `{"_type":"block","listItem":{}}`, "body[0].listItem", "block", false},
		{"level string", `{"_type":"block","listItem":"bullet","level":"2"}`, "body[0].level", "block", false},
		{"zero level", `{"_type":"block","listItem":"number","level":0}`, "", "", true},
		{"list item", `{"_type":"block","listItem":"bullet","level":2}`, "", "", true},
		{"deepest list level", `{"_type":"block","listItem":"bullet","level":8}`, "", "", true},
		{"list level past the deepest", `{"_type":"block","listItem":"bullet","level":9}`, "body[0].level", "block", false},
		{"huge list level", `{"_type":"block","listItem":"bullet","level":1e9}`, "body[0].level", "block", false},
		{"fractional list level", `{"_type":"block","listItem":"bullet","level":1.5}`, "body[0].level", "block", false},
		{"child text path", `{"_type":"block","children":[{"_type":"span","text":"a"},{"_type":"span","text":1}]}`, "body[0].children[1].text", "block", false},
		{"child without _type", `{"_type":"block","children":[{"text":"hello"}]}`, "", "", true},
		{"child without _type, bad text", `{"_type":"block","children":[{"text":1}]}`, "body[0].children[0].text", "block", false},
		{"child _type number", `{"_type":"block","children":[{"_type":1,"text":"a"}]}`, "body[0].children[0]._type", "block", false},
		{"child of another _type", `{"_type":"block","children":[{"_type":"span","text":"a"},{"_type":"image","text":"b"}]}`, "body[0].children[1]._type", "block", false},
		{"inserted global", `{"_type":"block","children":[{"_type":"span","text":"Call "},{"_type":"global","_key":"g","key":"phone"}]}`, "", "", true},
		{"inserted global without key", `{"_type":"block","children":[{"_type":"global","_key":"g"}]}`, "body[0].children[0].key", "block", false},
		{"inserted global with a value", `{"_type":"block","children":[{"_type":"global","key":"phone","text":"555 0100"}]}`, "body[0].children[0].text", "block", false},
		{"global in a codeBlock", `{"_type":"codeBlock","children":[{"_type":"global","key":"phone"}]}`, "body[0].children[0]._type", "codeBlock", false},
		{"codeBlock child of another _type", `{"_type":"codeBlock","children":[{"_type":"block","text":"x"}]}`, "body[0].children[0]._type", "codeBlock", false},
		{"markDef href path", `{"_type":"block","markDefs":[{"_key":"l","_type":"link","href":1}]}`, "body[0].markDefs[0].href", "block", false},
		{"video", `{"_type":"video","url":"https://www.youtube.com/watch?v=abc","title":"Demo"}`, "", "", true},
		{"video http", `{"_type":"video","url":"http://example.test/v"}`, "body[0].url", "video", false},
		{"video missing url", `{"_type":"video"}`, "body[0].url", "video", false},
		{"video script url", `{"_type":"video","url":"javascript:alert(1)"}`, "body[0].url", "video", false},
		{"gallery", `{"_type":"gallery","images":[` + img + `,` + img + `]}`, "", "", true},
		{"gallery empty", `{"_type":"gallery","images":[]}`, "body[0].images", "gallery", false},
		{"gallery bad image", `{"_type":"gallery","images":[` + img + `,{"src":"/x.png","alt":"","width":1,"height":1}]}`, "body[0].images[1].src", "gallery", false},
		{"divider", `{"_type":"divider","_key":"d1"}`, "", "", true},
		{"table", `{"_type":"table","headerRow":true,"rows":[{"_key":"r1","cells":["Plan","Price"]},{"cells":["Pro","10"]}]}`, "", "", true},
		{"table no rows", `{"_type":"table"}`, "body[0].rows", "table", false},
		{"table number cell", `{"_type":"table","rows":[{"cells":["a"]},{"cells":["b",2]}]}`, "body[0].rows[1].cells", "table", false},
		{"table headerRow string", `{"_type":"table","headerRow":"yes","rows":[{"cells":[]}]}`, "body[0].headerRow", "table", false},
		{"button", `{"_type":"button","text":"Sign up","href":"/signup/"}`, "", "", true},
		{"button absolute", `{"_type":"button","text":"Docs","href":"https://example.test/docs"}`, "", "", true},
		{"button empty text", `{"_type":"button","text":" ","href":"/signup/"}`, "body[0].text", "button", false},
		{"button script href", `{"_type":"button","text":"Go","href":"javascript:alert(1)"}`, "body[0].href", "button", false},
		{"button protocol-relative", `{"_type":"button","text":"Go","href":"//evil.example/"}`, "body[0].href", "button", false},
		{"code", `{"_type":"code","code":"fmt.Println()","language":"go"}`, "", "", true},
		{"codeBlock from spans", `{"_type":"codeBlock","children":[{"_type":"span","text":"x := 1"}]}`, "", "", true},
		{"code number", `{"_type":"code","code":42}`, "body[0].code", "code", false},
		{"code language number", `{"_type":"code","code":"x","language":7}`, "body[0].language", "code", false},
		{"codeBlock code number", `{"_type":"codeBlock","code":42}`, "body[0].code", "codeBlock", false},
		{"video children string", `{"_type":"video","url":"https://example.test/v","children":"bad"}`, "body[0].children", "video", false},
		{"divider bad markDefs", `{"_type":"divider","markDefs":{}}`, "body[0].markDefs", "divider", false},
		{"gallery bad child", `{"_type":"gallery","images":[` + img + `],"children":[1]}`, "body[0].children[0]", "gallery", false},
		{"table bad markDef", `{"_type":"table","rows":[{"cells":[]}],"markDefs":[{"_key":"k"}]}`, "body[0].markDefs[0]", "table", false},
		{"imported html", `{"_type":"importedHtml","html":"<marquee>hi</marquee>","blockName":"core/html","attrs":{"a":1}}`, "", "", true},
		{"imported html without html", `{"_type":"importedHtml","blockName":"acme/map"}`, "", "", true},
		{"imported html number", `{"_type":"importedHtml","html":1}`, "body[0].html", "importedHtml", false},
		{"imported html too large", `{"_type":"importedHtml","html":"` + strings.Repeat("x", MaxImportedHTML+1) + `"}`, "body[0].html", "importedHtml", false},
		{"button bad child text", `{"_type":"button","text":"Go","href":"/go/","children":[{"_type":"span","text":1}]}`, "body[0].children[0].text", "button", false},
		{"codeBlock bad span", `{"_type":"codeBlock","children":[{"_type":"span","text":1}]}`, "body[0].children[0].text", "codeBlock", false},
		{"unknown type", `{"_type":"embedHTML","html":"<script>"}`, "body[0]._type", "embedHTML", false},
		{"missing type", `{"text":"x"}`, "body[0]._type", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Type: "post", Slug: "pt", Lang: "en", Title: "T", Body: json.RawMessage(`[` + tc.block + `]`)}
			err := in.validate()
			if tc.wantValid {
				if err != nil {
					t.Fatalf("error = %v, want valid", err)
				}
				return
			}
			var ve ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error = %T %v, want ValidationError", err, err)
			}
			if ve.Field != "body" || ve.Path != tc.wantPath || ve.BlockType != tc.wantType {
				t.Fatalf("error field %q path %q type %q, want body %q %q (%s)", ve.Field, ve.Path, ve.BlockType, tc.wantPath, tc.wantType, ve.Msg)
			}
		})
	}
}

func TestBlockSchemaOlderVersionStillAccepted(t *testing.T) {
	saved := blockSchemas["divider"]
	t.Cleanup(func() { blockSchemas["divider"] = saved })
	needsStyle := func(b map[string]any) *blockProblem {
		if _, ok := b["style"].(string); !ok {
			return &blockProblem{".style", "divider style is required"}
		}
		return nil
	}
	blockSchemas["divider"] = []blockSchema{dividerBlockV1, needsStyle}
	if err := validateBody([]map[string]any{{"_type": "divider"}}); err != nil {
		t.Fatalf("block valid under version 1 = %v, want accepted", err)
	}

	rejectAll := func(map[string]any) *blockProblem { return &blockProblem{".old", "old shape"} }
	blockSchemas["divider"] = []blockSchema{rejectAll, needsStyle}
	err := validateBody([]map[string]any{{"_type": "divider"}})
	var ve ValidationError
	if !errors.As(err, &ve) || ve.Path != "body[0].style" {
		t.Fatalf("error = %v, want the newest version's problem at body[0].style", err)
	}
}

func TestValidateBodyCountsEveryUseOfAnAddress(t *testing.T) {
	address := "/" + strings.Repeat("a", 10<<10-1)
	const most = MaxBodyBytes / (10 << 10)
	columns := func(block string) string {
		return `{"_type":"sectionColumns","columns":[{"blocks":[` + block + `]},{"blocks":[]}]}`
	}
	for _, tt := range []struct{ name, body, path string }{
		{"at the limit", linkedText(address, most, ""), ""},
		{"one block over it", linkedText(address, most+1, ""), "body[0]"},
		{"blocks over it together", linkedText(address, most, "") + `,{"_type":"divider"},` + linkedText(address, 1, ""), "body[2]"},
		{"in a column", linkedText(address, most, "") + "," + columns(linkedText(address, 1, "")), "body[1]"},
		{"one mark twice", `{"_type":"block","markDefs":[{"_type":"link","_key":"l","href":"` + address + `"}],"children":[{"text":"a","marks":[` + strings.Repeat(`"l",`, most) + `"l"]}]}`, "body[0]"},
	} {
		var blocks []map[string]any
		if err := json.Unmarshal([]byte("["+tt.body+"]"), &blocks); err != nil {
			t.Fatal(err)
		}
		problem, refused := errors.AsType[ValidationError](validateBody(blocks))
		if refused != (tt.path != "") || problem.Path != tt.path {
			t.Errorf("%s: refused %v at %q, want %q", tt.name, refused, problem.Path, tt.path)
		}
	}
}

func TestValidateBodyCountsInsertedGlobals(t *testing.T) {
	text := func(n int) string {
		return `{"_type":"block","children":[{"_type":"span","text":"a"}` + strings.Repeat(`,{"_type":"global","_key":"g","key":"phone"}`, n) + `]}`
	}
	answer := func(block string) string {
		return `{"_type":"sectionFaq","items":[{"question":"q","answer":[` + block + `]}]}`
	}
	for _, tt := range []struct{ name, body, path string }{
		{"at the limit", text(MaxBodyGlobals-1) + "," + answer(text(1)), ""},
		{"one block over it", text(MaxBodyGlobals + 1), "body[0]"},
		{"blocks over it together", text(MaxBodyGlobals-1) + `,{"_type":"divider"},` + answer(text(2)), "body[2]"},
	} {
		var blocks []map[string]any
		if err := json.Unmarshal([]byte("["+tt.body+"]"), &blocks); err != nil {
			t.Fatal(err)
		}
		problem, refused := errors.AsType[ValidationError](validateBody(blocks))
		if refused != (tt.path != "") || problem.Path != tt.path {
			t.Errorf("%s: refused %v at %q, want %q", tt.name, refused, problem.Path, tt.path)
		}
		if refused && !strings.Contains(problem.Msg, "at most 1000 global values") {
			t.Errorf("%s: message %q does not name the limit", tt.name, problem.Msg)
		}
	}
}

// The image is checked the same way in a block, a gallery and a section.
func TestValidateBodyChecksImagePlaceholders(t *testing.T) {
	const library, threeByThree = `"LATI:j|cfQ|c|co1fQo1fQfQfQfQ"`, `"KATI:j|cfQ|c|co1fQo1fQ"`
	for _, tt := range []struct {
		name, blurhash string
		refused        bool
	}{
		{"from the library", library, false},
		{"another number of parts", threeByThree, true},
		{"parts missing", `"LATI:j"`, true},
		{"a character blurhash has not", `"LATI:j|cfQ|c|co1fQo1fQfQfQ\""`, true},
		{"empty", `""`, true},
		{"not a string", `28`, true},
	} {
		image := `"src":"/media/a.png","alt":"","width":1,"height":1,"blurhash":` + tt.blurhash
		for path, block := range map[string]string{
			"body[0].blurhash":           `{"_type":"image",` + image + `}`,
			"body[0].images[0].blurhash": `{"_type":"gallery","images":[{` + image + `}]}`,
			"body[0].image.blurhash":     `{"_type":"sectionHero","schemaVersion":1,"heading":"H","image":{` + image + `}}`,
		} {
			var blocks []map[string]any
			if err := json.Unmarshal([]byte("["+block+"]"), &blocks); err != nil {
				t.Fatal(err)
			}
			problem, refused := errors.AsType[ValidationError](validateBody(blocks))
			if refused != tt.refused || refused && problem.Path != path {
				t.Errorf("%s: refused %v at %q, want %v at %q", tt.name, refused, problem.Path, tt.refused, path)
			}
		}
	}
}

func TestImportedHTMLCount(t *testing.T) {
	tests := []struct {
		body string
		want int
	}{
		{`[]`, 0},
		{`not json`, 0},
		{`[{"_type":"block"},{"_type":"importedHtml","html":"a"},{"_type":"importedHtml"}]`, 2},
	}
	for _, tt := range tests {
		if got := ImportedHTMLCount([]byte(tt.body)); got != tt.want {
			t.Errorf("ImportedHTMLCount(%s) = %d, want %d", tt.body, got, tt.want)
		}
	}
}

func TestValidLinkHref(t *testing.T) {
	for href, want := range map[string]bool{
		"https://example.com/a":       true,
		"http://example.com":          true,
		"/about/":                     true,
		"mailto:ann@example.com":      true,
		"MAILTO:ann@example.com":      true,
		"mailto:":                     false,
		"mailto:a b@example.com":      false,
		"tel:+15550100":               true,
		"TEL:+15550100":               true,
		"tel:":                        false,
		"tel:+1 555 0100":             false,
		"tel:+1555\\0100":             false,
		"javascript:alert(1)":         false,
		"JavaScript:alert(1)":         false,
		"data:text/html,x":            false,
		"vbscript:msgbox":             false,
		"//evil.example/":             false,
		"/\\evil.example/":            false,
		"#top":                        false,
		"about.html":                  false,
		"":                            false,
		"https://example.com/\x00bad": false,
	} {
		if got := ValidLinkHref(href); got != want {
			t.Errorf("ValidLinkHref(%q) = %v, want %v", href, got, want)
		}
	}
}

// The addresses add up to 2^32 bytes, which a 32-bit int counts as none. Such a
// build is made with GOARCH=386, and only it can show a count that wraps.
func TestLinkAddressesAreCountedPastAnInt32(t *testing.T) {
	var block map[string]any
	if err := json.Unmarshal([]byte(linkedText("/"+strings.Repeat("a", 1<<20-1), 4096, "")), &block); err != nil {
		t.Fatal(err)
	}
	if err := validateBody([]map[string]any{block}); err == nil || !strings.Contains(err.Error(), "the addresses of the links") {
		t.Errorf("validate: error %v, want a refusal of the addresses", err)
	}
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	markdown, err := writeAlone(json.RawMessage("["+string(raw)+"]"), 4<<20)
	if err != nil || !strings.HasPrefix(markdown, "<!-- sill:block") {
		t.Errorf("export: error %v, want the block as a comment", err)
	}
}
