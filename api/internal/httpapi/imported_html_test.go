package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/auth"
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
