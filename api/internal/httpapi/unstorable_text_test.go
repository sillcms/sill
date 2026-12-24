package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/languages"
	"gocms/api/internal/media"
	"gocms/api/internal/testdb"
	"gocms/api/openapi"
)

// PostgreSQL stores neither bytes that are not UTF-8 nor a NUL character, so
// text with either is the caller's mistake on every route that reads.
func TestUnstorableTextIsNotAServerError(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Media = media.NewStore(d.Pool, nil, &testdb.Notifier{}, nil)
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	checked := 0
	check := func(path, name string) {
		t.Helper()
		for _, text := range []string{"%ff", "a%00b"} {
			status, body := request(t, app, http.MethodGet, strings.Replace(path, "{text}", text, 1), adminToken, "")
			// A menu location is read from the path as written, escapes and all,
			// so it is ordinary text that no menu has.
			if strings.HasPrefix(path, "/api/public/v1/menus/{text}/") && status == http.StatusOK &&
				strings.Contains(strings.ToLower(string(body)), `"location":"`+text+`"`) {
				continue
			}
			if status < http.StatusBadRequest || status >= http.StatusInternalServerError {
				t.Errorf("GET %s with %s=%s = %d %s, want a 4xx", path, name, text, status, body)
			}
		}
		checked++
	}
	pathParam := regexp.MustCompile(`\{([A-Za-z_]+)\}`)
	for prefix, raw := range map[string][]byte{"": openapi.Admin, "/api/public/v1": openapi.Public} {
		for path, params := range readParameters(t, raw) {
			// A route whose dependency this test leaves out fails for any value.
			plain := prefix + pathParam.ReplaceAllString(path, "en")
			if status, _ := request(t, app, http.MethodGet, plain, adminToken, ""); status >= http.StatusInternalServerError {
				continue
			}
			for _, name := range params {
				if strings.Contains(path, "{"+name+"}") {
					check(prefix+pathParam.ReplaceAllStringFunc(path, func(p string) string {
						if p == "{"+name+"}" {
							return "{text}"
						}
						return "en"
					}), name)
					continue
				}
				check(plain+"?"+url.QueryEscape(name)+"={text}", name)
			}
		}
	}
	if checked < 100 {
		t.Errorf("checked %d parameters, want most of the documented ones", checked)
	}

	cursor := base64.RawURLEncoding.EncodeToString([]byte(`{"name":"a\u0000b","slug":"a\u0000b","id":"` + uuid.NewString() + `"}`))
	if status, body := request(t, app, http.MethodGet, "/api/public/v1/terms?taxonomy=tag&lang=en&cursor="+cursor, "", ""); status != http.StatusUnprocessableEntity {
		t.Errorf("a term cursor with a NUL = %d %s, want 422", status, body)
	}
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/terms", adminToken, `{"taxonomy":"tag","lang":"en","name":"a\u0000b","slug":"nul"}`); status != http.StatusUnprocessableEntity {
		t.Errorf("a term name with a NUL = %d %s, want 422", status, body)
	}
}

// readParameters returns the path and query parameters of each GET operation
// that raw describes, by path.
func readParameters(t *testing.T, raw []byte) map[string][]string {
	t.Helper()
	type parameter struct {
		Ref  string `json:"$ref"`
		In   string `json:"in"`
		Name string `json:"name"`
	}
	var doc struct {
		Paths map[string]struct {
			Parameters []parameter `json:"parameters"`
			Get        *struct {
				Parameters []parameter `json:"parameters"`
			} `json:"get"`
		} `json:"paths"`
		Components struct {
			Parameters map[string]parameter `json:"parameters"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	found := map[string][]string{}
	for _, path := range slices.Sorted(maps.Keys(doc.Paths)) {
		item := doc.Paths[path]
		if item.Get == nil {
			continue
		}
		for _, p := range slices.Concat(item.Parameters, item.Get.Parameters) {
			if name, ok := strings.CutPrefix(p.Ref, "#/components/parameters/"); ok {
				p = doc.Components.Parameters[name]
			}
			if p.In == "path" || p.In == "query" {
				found[path] = append(found[path], p.Name)
			}
		}
	}
	return found
}
