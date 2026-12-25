package content

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestValidateSEOFieldTypes(t *testing.T) {
	tests := []struct {
		name  string
		seo   string
		valid bool
	}{
		{"all strings", `{"title":"T","description":"D","robots":"noindex","canonical":"/a/","og_image":"https://cdn.example.test/a.png"}`, true},
		{"numeric title", `{"title":1}`, false},
		{"numeric description", `{"description":123}`, false},
		{"numeric robots", `{"robots":1}`, false},
		{"array canonical", `{"canonical":["/a/"]}`, false},
		{"object og_image", `{"og_image":{"src":"/a.png"}}`, false},
		{"null title", `{"title":null}`, false},
		{"canonical site path", `{"canonical":"/blog/a/"}`, true},
		{"canonical absolute https", `{"canonical":"https://example.test/a/"}`, true},
		{"canonical protocol-relative", `{"canonical":"//evil.example/a/"}`, false},
		{"canonical backslash", `{"canonical":"/\\evil.example"}`, false},
		{"canonical javascript", `{"canonical":"javascript:alert(1)"}`, false},
		{"canonical phone number", `{"canonical":"tel:+15550100"}`, false},
		{"canonical relative", `{"canonical":"a/b"}`, false},
		{"canonical control character", `{"canonical":"/a\tb/"}`, false},
		{"og_image site path", `{"og_image":"/media/a.png"}`, true},
		{"og_image data URL", `{"og_image":"data:image/png;base64,AAAA"}`, false},
		{"og_image phone number", `{"og_image":"tel:+15550100"}`, false},
		{"og_image protocol-relative", `{"og_image":"//evil.example/a.png"}`, false},
		{"mixed-case keys", `{"Canonical":"/blog/a/","og_imAge":"https://cdn.example.test/a.png"}`, true},
		{"mixed-case canonical protocol-relative", `{"Canonical":"//evil.example/a/"}`, false},
		{"mixed-case og_image data URL", `{"og_imAge":"data:image/png;base64,AAAA"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Type: "post", Slug: "seo", Lang: "en", Title: "T", SEO: json.RawMessage(tc.seo)}
			assertValid(t, in.validate(), tc.valid, "seo")
		})
	}
}

func TestValidatePortableTextFieldTypes(t *testing.T) {
	tests := []struct {
		name  string
		block string
		valid bool
	}{
		{"valid text block", `{"_type":"block","children":[{"_type":"span","text":"Hi","marks":["strong","l1"]}],"markDefs":[{"_key":"l1","_type":"link","href":"/a/"}]}`, true},
		{"no children or markDefs", `{"_type":"block"}`, true},
		{"children string", `{"_type":"block","children":"not-an-array"}`, false},
		{"child not an object", `{"_type":"block","children":["Hi"]}`, false},
		{"child text missing", `{"_type":"block","children":[{"_type":"span"}]}`, false},
		{"child text number", `{"_type":"block","children":[{"_type":"span","text":5}]}`, false},
		{"marks string", `{"_type":"block","children":[{"_type":"span","text":"Hi","marks":"strong"}]}`, false},
		{"marks with number", `{"_type":"block","children":[{"_type":"span","text":"Hi","marks":["strong",1]}]}`, false},
		{"markDefs object", `{"_type":"block","markDefs":{"_key":"l1"}}`, false},
		{"markDef not an object", `{"_type":"block","markDefs":["l1"]}`, false},
		{"markDef key number", `{"_type":"block","markDefs":[{"_key":1,"_type":"link","href":"/a/"}]}`, false},
		{"markDef type missing", `{"_type":"block","markDefs":[{"_key":"l1","href":"/a/"}]}`, false},
		{"markDef href number", `{"_type":"block","markDefs":[{"_key":"l1","_type":"link","href":7}]}`, false},
		{"markDef without href", `{"_type":"block","markDefs":[{"_key":"c1","_type":"comment"}]}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Type: "post", Slug: "pt", Lang: "en", Title: "T", Body: json.RawMessage(`[` + tc.block + `]`)}
			assertValid(t, in.validate(), tc.valid, "body")
		})
	}
}

func assertValid(t *testing.T, err error, valid bool, field string) {
	t.Helper()
	if valid {
		if err != nil {
			t.Fatalf("error = %v, want valid", err)
		}
		return
	}
	var ve ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error = %T %v, want ValidationError", err, err)
	}
	if ve.Field != field {
		t.Fatalf("field = %q, want %q", ve.Field, field)
	}
}

func TestValidateSEOAIUsage(t *testing.T) {
	tests := []struct {
		name  string
		seo   string
		valid bool
	}{
		{"absent", `{}`, true},
		{"empty object", `{"ai_usage":{}}`, true},
		{"all set", `{"ai_usage":{"search":true,"ai_input":false,"ai_train":false}}`, true},
		{"one set", `{"ai_usage":{"ai_train":false}}`, true},
		{"string yes", `{"ai_usage":{"ai_train":"yes"}}`, false},
		{"string no", `{"ai_usage":{"ai_train":"no"}}`, false},
		{"number", `{"ai_usage":{"search":1}}`, false},
		{"null value", `{"ai_usage":{"ai_input":null}}`, false},
		{"unknown key", `{"ai_usage":{"ai-train":false}}`, false},
		{"null object", `{"ai_usage":null}`, false},
		{"array", `{"ai_usage":[false]}`, false},
		{"string", `{"ai_usage":"no"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Type: "post", Slug: "seo", Lang: "en", Title: "T", SEO: json.RawMessage(tc.seo)}
			err := in.validate()
			if tc.valid {
				if err != nil {
					t.Fatalf("validate(%s) = %v, want nil", tc.seo, err)
				}
				return
			}
			if _, ok := errors.AsType[AIUsageError](err); !ok {
				t.Fatalf("validate(%s) = %v, want AIUsageError", tc.seo, err)
			}
		})
	}
}
