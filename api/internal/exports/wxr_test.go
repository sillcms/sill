package exports

import (
	"strings"
	"testing"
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
		{"unknown blocks render nothing", `[{"_type":"widget"}]`, ``},
	} {
		if got := bodyHTML([]byte(tc.body), "https://s.example"); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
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
