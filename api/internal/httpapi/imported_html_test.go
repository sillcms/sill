package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/gutenberg"
	"gocms/api/internal/testdb"
)

func TestPublicBodyDropsImportedHTML(t *testing.T) {
	site, err := url.Parse("https://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	body := `[{"_type":"block","children":[{"_type":"span","text":"Kept"}]},` +
		`{"_type":"importedHtml","html":"<script>leak()</script>","blockName":"core/html"},` +
		`{"_type":"image","src":"/media/a.jpg","alt":"","width":1,"height":1}]`
	got := string(publicBody(json.RawMessage(body), site))
	want := `[{"_type":"block","children":[{"_type":"span","text":"Kept"}]},` +
		`{"_type":"image","alt":"","height":1,"src":"https://example.test/media/a.jpg","width":1}]`
	if got != want {
		t.Errorf("publicBody = %s\nwant %s", got, want)
	}
	if got := string(publicBody(json.RawMessage(`{"not":"an array"}`), site)); got != `[]` {
		t.Errorf("publicBody(unreadable) = %s, want []", got)
	}
}

// A published entry holding an imported HTML block serves none of that HTML
// through the public API, while the admin API counts the block and can filter
// on it.
func TestImportedHTMLHiddenFromVisitors(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	const secret = "imported-secret-7f3a"
	body := `[{"_type":"block","children":[{"_type":"span","text":"Visible paragraph"}]},` +
		`{"_type":"importedHtml","html":"<div class=\"` + secret + `\"><script>` + secret + `()</script></div>","blockName":"core/html","attrs":{"note":"` + secret + `"}}]`
	id, _ := insertPublicAPIEntry(t, pool, lang, "imported-entry", "published", &published, nil, body, "")
	insertPublicAPIEntry(t, pool, lang, "plain-entry", "published", &published, nil, `[]`, "")

	for _, path := range []string{
		"/api/public/v1/entries/post/" + lang + "/imported-entry",
		"/api/public/v1/entries?type=post&lang=" + lang,
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d, body %s", path, status, raw)
		}
		if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "importedHtml") {
			t.Errorf("GET %s leaks imported HTML: %s", path, raw)
		}
		if !strings.Contains(string(raw), "Visible paragraph") {
			t.Errorf("GET %s lost the converted paragraph: %s", path, raw)
		}
	}

	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+id.String(), token, nil)
	if status != http.StatusOK {
		t.Fatalf("admin GET status = %d, body %s", status, raw)
	}
	var one struct {
		Data struct {
			Count int `json:"imported_html_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &one); err != nil {
		t.Fatal(err)
	}
	if one.Data.Count != 1 {
		t.Errorf("admin imported_html_count = %d, want 1", one.Data.Count)
	}

	list := func(filter string) []string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?lang="+lang+"&imported_html="+filter, token, nil)
		if status != http.StatusOK {
			t.Fatalf("admin list imported_html=%s status = %d, body %s", filter, status, raw)
		}
		var page struct {
			Data []struct {
				Slug  string `json:"slug"`
				Count int    `json:"imported_html_count"`
			} `json:"data"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range page.Data {
			out = append(out, e.Slug+":"+strconv.Itoa(e.Count))
		}
		if page.Total != len(out) {
			t.Errorf("imported_html=%s total = %d, listed %d", filter, page.Total, len(out))
		}
		return out
	}
	if got := list("true"); len(got) != 1 || got[0] != "imported-entry:1" {
		t.Errorf("imported_html=true lists %v, want [imported-entry:1]", got)
	}
	if got := list("false"); len(got) != 1 || got[0] != "plain-entry:0" {
		t.Errorf("imported_html=false lists %v, want [plain-entry:0]", got)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?imported_html=maybe", token, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("imported_html=maybe status = %d, body %s", status, raw)
	}
}

func TestPublicBodyDropsUnsafeLinks(t *testing.T) {
	site, err := url.Parse("https://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	link := func(key, href string) string {
		return `{"_type":"link","_key":"` + key + `","href":"` + href + `"}`
	}
	body := `[{"_type":"block","markDefs":[` + link("bad", "javascript:alert(1)") + `,` + link("data", "data:text/html,x") + `,` + link("slash", `/a\\b/`) + `,` +
		link("ok", "https://example.com/") + `,` + link("mail", "mailto:a@example.com") + `,` + link("phone", "tel:+15550100") + `,{"_type":"link","_key":"none"}],` +
		`"children":[{"_type":"span","text":"a","marks":["bad","strong"]},{"_type":"span","text":"b","marks":["data","slash"]},` +
		`{"_type":"span","text":"c","marks":["ok"]},{"_type":"span","text":"d","marks":["mail","none"]},{"_type":"span","text":"e","marks":["phone"]}]},` +
		`{"_type":"button","text":"Go","href":"javascript:alert(1)"},{"_type":"button","text":"Ok","href":"/go/"}]`
	got := string(publicBody(json.RawMessage(body), site))
	want := `[{"_type":"block","children":[{"_type":"span","marks":["strong"],"text":"a"},{"_type":"span","marks":[],"text":"b"},` +
		`{"_type":"span","marks":["ok"],"text":"c"},{"_type":"span","marks":["mail"],"text":"d"},{"_type":"span","marks":["phone"],"text":"e"}],` +
		`"markDefs":[` + `{"_key":"ok","_type":"link","href":"https://example.com/"},{"_key":"mail","_type":"link","href":"mailto:a@example.com"},{"_key":"phone","_type":"link","href":"tel:+15550100"}]},` +
		`{"_type":"button","href":"/go/","text":"Ok"}]`
	if got != want {
		t.Errorf("publicBody = %s\nwant %s", got, want)
	}
}

// javascript: and data: links reach no public read: the converter keeps the
// paragraphs that hold them as imported HTML, which the public API drops, and
// a link already stored in a body (saved before this check, or by an editor)
// loses its target and keeps its text.
func TestUnsafeLinksHiddenFromVisitors(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)

	converted := gutenberg.Convert(strings.Join([]string{
		`<!-- wp:paragraph --><p>Safe <a href="https://example.com/ok">link</a></p><!-- /wp:paragraph -->`,
		`<!-- wp:paragraph --><p><a href="javascript:alert(1)">script link</a></p><!-- /wp:paragraph -->`,
		`<!-- wp:paragraph --><p><a href="data:text/html;base64,PHNjcmlwdD4=">data link</a></p><!-- /wp:paragraph -->`,
		`<p>Classic <a href="javascript:alert(2)">link</a></p>`,
	}, "\n\n"), gutenberg.Options{})
	if got := content.ImportedHTMLCount(converted.Body); got != 3 {
		t.Fatalf("Convert kept %d blocks as HTML, want 3\nbody: %s", got, converted.Body)
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(converted.Body, &blocks); err != nil {
		t.Fatal(err)
	}
	blocks = append(blocks, json.RawMessage(`{"_type":"block","_key":"s","style":"normal","markDefs":[{"_type":"link","_key":"x","href":"javascript:alert(3)"},{"_type":"link","_key":"y","href":"data:text/html,x"}],"children":[{"_type":"span","text":"Stored text","marks":["x"]},{"_type":"span","text":" more","marks":["y"]}]}`))
	body, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}

	id, _ := insertPublicAPIEntry(t, pool, lang, "unsafe-links", "published", &published, nil, string(body), "")
	termID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', $2, 'unsafe-links', 'Unsafe links', $3)`, termID, lang, uuid.New()); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
		t.Fatalf("link term: %v", err)
	}

	check := func(what string, raw []byte) {
		t.Helper()
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "javascript:") || strings.Contains(lower, "data:text") {
			t.Errorf("%s leaks an unsafe link: %s", what, raw)
		}
		for _, want := range []string{"https://example.com/ok", "Stored text"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s lost %q: %s", what, want, raw)
			}
		}
	}
	for _, path := range []string{
		"/api/public/v1/entries/post/" + lang + "/unsafe-links",
		"/api/public/v1/entries?type=post&lang=" + lang,
		"/api/public/v1/terms/tag/" + lang + "/unsafe-links/entries",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d, body %s", path, status, raw)
		}
		check("GET "+path, raw)
	}

	editor := tokenFor(t, pool, "editor")
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/preview-links", editor, map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("create preview link: %d %s", status, raw)
	}
	var link struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &link); err != nil {
		t.Fatal(err)
	}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": link.Data.Token})
	if status != http.StatusOK {
		t.Fatalf("open preview: %d %s", status, raw)
	}
	check("preview", raw)
}
