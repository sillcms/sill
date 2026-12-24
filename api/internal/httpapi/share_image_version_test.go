package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// The themes show seo.og_image when an entry has no cover, so every public
// read carries that file's version, and replacing the file changes it.
func TestShareImageVersionFollowsTheFile(t *testing.T) {
	app, pool, _ := mediaApp(t)
	owner := roleToken(t, pool, "author")
	status, body := upload(t, app, owner, "share.png", sizedPNG(t, 8, 6))
	if status != http.StatusCreated {
		t.Fatalf("upload = %d %s", status, body)
	}
	type uploaded struct {
		Data struct {
			ID     string `json:"id"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	var file uploaded
	if err := json.Unmarshal(body, &file); err != nil {
		t.Fatal(err)
	}
	id, termID := uuid.New(), uuid.New()
	lang := "x" + strings.ReplaceAll(id.String(), "-", "")[:8]
	for _, insert := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $1, false)`, []any{lang}},
		{`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, seo, published_at)
			VALUES ($1, 'post', 'shared', $2, $1, 'published', 'T', jsonb_build_object('og_image', $3::text), now())`, []any{id, lang, file.Data.URL}},
		{`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, seo, published_at)
			VALUES ($1, 'post', 'elsewhere', $2, $1, 'published', 'T', '{"og_image":"https://cdn.example.test/a.png"}', now())`, []any{uuid.New(), lang}},
		{`INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, 'category', $2, 'news', 'News', $1)`, []any{termID, lang}},
		{`INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, []any{id, termID}},
	} {
		if _, err := pool.Exec(t.Context(), insert.query, insert.args...); err != nil {
			t.Fatal(err)
		}
	}

	type entry struct {
		Slug    string  `json:"slug"`
		Version *string `json:"og_image_version"`
	}
	get := func(t *testing.T, path string) (int, []byte) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, raw
	}
	check := func(want string) {
		t.Helper()
		for _, path := range []string{"entries?lang=" + lang, "terms/category/" + lang + "/news/entries"} {
			status, raw := get(t, "/api/public/v1/"+path)
			if status != http.StatusOK {
				t.Fatalf("%s = %d %s", path, status, raw)
			}
			found := false
			for _, e := range decodeData[[]entry](t, raw) {
				switch e.Slug {
				case "shared":
					found = true
					if e.Version == nil || *e.Version != want {
						t.Errorf("%s: og_image_version = %v, want %s", path, deref(e.Version), want)
					}
				case "elsewhere":
					if e.Version != nil {
						t.Errorf("%s: og_image_version = %q for a file outside the library", path, *e.Version)
					}
				}
			}
			if !found {
				t.Errorf("%s does not list the entry: %s", path, raw)
			}
		}
		status, raw := get(t, "/api/public/v1/entries/post/"+lang+"/shared")
		if status != http.StatusOK {
			t.Fatalf("detail = %d %s", status, raw)
		}
		if e := decodeData[entry](t, raw); e.Version == nil || *e.Version != want {
			t.Errorf("detail: og_image_version = %v, want %s", deref(e.Version), want)
		}
	}
	check(file.Data.SHA256[:8])

	if status, body = replaceFile(t, app, owner, file.Data.ID, "b.png", sizedPNG(t, 12, 6)); status != http.StatusOK {
		t.Fatalf("replace = %d %s", status, body)
	}
	var replaced uploaded
	if err := json.Unmarshal(body, &replaced); err != nil {
		t.Fatal(err)
	}
	if replaced.Data.SHA256 == file.Data.SHA256 {
		t.Fatal("replace kept the sha256")
	}
	check(replaced.Data.SHA256[:8])
}

func deref(s *string) string {
	if s == nil {
		return "none"
	}
	return *s
}
