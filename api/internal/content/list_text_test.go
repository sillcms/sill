package content_test

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestTextLimitedListKeepsImportedHTMLCount(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	bodies := map[string]string{
		"count-two":    `[{"_type":"block"},{"_type":"importedHtml","html":"a"},{"_type":"importedHtml"}]`,
		"empty-array":  `[]`,
		"null-block":   `[{"_type":"importedHtml"},null]`,
		"scalar-block": `[{"_type":"importedHtml"},1]`,
		"scalar-type":  `[{"_type":1},{"_type":"importedHtml"}]`,
		"null-type":    `[{"_type":null},{"_type":"importedHtml"}]`,
		"object":       `{"_type":"importedHtml"}`,
		"null":         `null`,
		"string":       `"x"`,
	}
	for slug, body := range bodies {
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
			VALUES ($1, 'post', $2, 'en', $3, 'draft', $2, $4::jsonb)`, uuid.New(), slug, uuid.New(), body); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
	}

	list, err := store.ListAll(t.Context(), content.ListFilter{Type: "post", TextBytes: 1, Limit: 100})
	if err != nil {
		t.Fatalf("list with text limit: %v", err)
	}
	if len(list) != len(bodies) {
		t.Fatalf("listed %d entries, want %d", len(list), len(bodies))
	}
	for _, e := range list {
		if !e.BodyOmitted || len(e.Body) != 0 {
			t.Errorf("%s body omitted %t with %d body bytes, want omitted", e.Slug, e.BodyOmitted, len(e.Body))
		}
		if want := content.ImportedHTMLCount([]byte(bodies[e.Slug])); e.ImportedHTMLCount != want {
			t.Errorf("%s imported_html_count = %d, want %d", e.Slug, e.ImportedHTMLCount, want)
		}
	}
}
