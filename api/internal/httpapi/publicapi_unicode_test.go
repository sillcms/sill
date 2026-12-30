package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestPublicAPIUnicodeSlug(t *testing.T) {
	app, pool := testApp(t)
	lang := publicAPILanguage(t, pool)
	published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	insertPublicAPIEntry(t, pool, lang, "معلومات-الزوار", "published", &published, nil, "", "")
	if _, err := pool.Exec(context.Background(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES (gen_random_uuid(), 'tag', $1, 'שלום', 'Shalom', gen_random_uuid())`, lang); err != nil {
		t.Fatal(err)
	}

	// The canonical encoded spelling, and another spelling that canonicalises
	// to the same slug, read the same entry.
	for name, spelling := range map[string]string{
		"encoded":   "%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1",
		"raw UTF-8": "معلومات-الزوار",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/"+spelling, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s: status = %d, body %s", name, status, raw)
		}
		entry := decodePublicAPIBody(t, raw)["data"].(map[string]any)
		if entry["slug"] != "معلومات-الزوار" {
			t.Errorf("%s: slug = %v", name, entry["slug"])
		}
		want := "https://example.test/" + lang + "/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/"
		if entry["url"] != want {
			t.Errorf("%s: url = %v, want %s", name, entry["url"], want)
		}
	}

	// Uppercase Cyrillic canonicalises to the stored lowercase spelling.
	insertPublicAPIEntry(t, pool, lang, "привет", "published", &published, nil, "", "")
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+lang+"/%D0%9F%D1%80%D0%B8%D0%B2%D0%B5%D1%82", "", nil)
	if status != http.StatusOK {
		t.Fatalf("uppercase Cyrillic: status = %d, body %s", status, raw)
	}
	if got := decodePublicAPIBody(t, raw)["data"].(map[string]any)["slug"]; got != "привет" {
		t.Errorf("uppercase Cyrillic: slug = %v", got)
	}

	// A term archive reads the same way.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/tag/"+lang+"/%D7%A9%D7%9C%D7%95%D7%9D", "", nil)
	if status != http.StatusOK {
		t.Fatalf("term: status = %d, body %s", status, raw)
	}
}
