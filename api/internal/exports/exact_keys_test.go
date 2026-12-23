package exports

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/content"
)

func TestExportReadsOnlyExactBodyKeys(t *testing.T) {
	const image = `<figure><img src="https://s.example/media/a.png" alt="A" width="1" height="1"></figure>`
	for _, tc := range []struct{ name, body, want string }{
		{"image address",
			`[{"_type":"image","src":"/media/a.png","SRC":"https://other.example/x.gif","alt":"A","width":1,"height":1}]`,
			image},
		{"gallery items",
			`[{"_type":"gallery","images":[{"src":"/media/a.png","Src":"https://other.example/x.gif","alt":"A","width":1,"height":1}],
				"Images":[{"src":"/media/b.png","alt":"B","width":1,"height":1}]}]`,
			image},
		{"button and link targets",
			`[{"_type":"button","text":"Go","href":"/a","HREF":"/b"},
				{"_type":"block","markDefs":[{"_key":"k","_type":"link","href":"/a","Href":"/b"}],"children":[{"_type":"span","text":"go","marks":["k"]}]}]`,
			`<p><a href="/a">Go</a></p><p><a href="/a">go</a></p>`},
		{"wrong type under another spelling",
			`[{"_type":"block","children":[{"_type":"span","text":"keep","TEXT":5}]},{"_type":"divider","TITLE":5}]`,
			`<p>keep</p><hr>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The case is only meaningful for a body that can be saved.
			in := content.Input{Type: "post", Slug: "keys", Lang: "en", Title: "Keys", Body: []byte(tc.body)}
			if err := in.Validate(); err != nil {
				t.Fatalf("validate: %v", err)
			}
			if got := bodyHTML(in.Body, "https://s.example"); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// A body stored before the body rules may hold any address.
func TestExportDropsImageAddressTheBodyRulesRefuse(t *testing.T) {
	for _, src := range []string{"https://other.example/x.gif", "//other.example/x.gif", "/media/../x", "/media/a.png?x=1", ""} {
		body := `[{"_type":"image","src":"` + src + `","alt":"A","width":1,"height":1}]`
		if got, want := bodyHTML([]byte(body), "https://s.example"), `<figure></figure>`; got != want {
			t.Errorf("src %q: got %s, want %s", src, got, want)
		}
	}
}

func TestExportMediaReadsOnlyExactBodyKeys(t *testing.T) {
	body := []byte(`[{"_type":"image","src":"/media/a.png","SRC":"/media/b.png"},
		{"_type":"gallery","images":[{"src":"/media/c.png","Src":"/media/d.png"}]}]`)
	want := []string{"a.png", "c.png"}
	if got := mediaKeys(content.Entry{Body: body}, "https://s.example"); !slices.Equal(got, want) {
		t.Errorf("mediaKeys = %v, want %v", got, want)
	}
	if got := bodyImageKeys(body, "https://s.example"); !slices.Equal(got, want) {
		t.Errorf("bodyImageKeys = %v, want %v", got, want)
	}
}

// A field added to ptBlock without its key would be missing from every export.
func TestExportKeysCoverEveryBlockField(t *testing.T) {
	fields := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Slice, reflect.Pointer:
			walk(typ.Elem())
		case reflect.Struct:
			for i := range typ.NumField() {
				f := typ.Field(i)
				if !f.Anonymous {
					name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
					fields[name] = true
				}
				walk(f.Type)
			}
		}
	}
	walk(reflect.TypeFor[ptBlock]())
	for name := range fields {
		if !ptKeys[name] {
			t.Errorf("ptKeys lacks %q, which ptBlock reads", name)
		}
	}
}

// A body stored before the body rules may hold a number no float64 can.
func TestExportKeepsABodyWithANumberItDoesNotRead(t *testing.T) {
	body := []byte(`[{"_type":"block","children":[{"_type":"span","text":"keep"}],"old":1e400}]`)
	if got, want := bodyHTML(body, "https://s.example"), `<p>keep</p>`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
