package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestAdminEntryListFilters(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	token, _, err := auth.NewStore(pool).CreateToken(ctx, testdb.User(t, pool, "editor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	group := uuid.New()
	// Other tests in this package leave entries behind; the marker keeps the
	// expected results to this test's rows.
	marker := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	one, two := "filter-one-"+marker, "filter-two-"+marker
	for _, e := range []struct{ typ, slug, status, title string }{
		{"post", one, "draft", "50% off " + marker},
		{"page", two, "published", "Fifty off " + marker},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, $2, $3, 'en', $4, $5, $6, CASE WHEN $5 = 'published' THEN now() END)`,
			uuid.New(), e.typ, e.slug, uuid.New(), e.status, e.title); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET translation_group = $1 WHERE slug = $2`, group, two); err != nil {
		t.Fatal(err)
	}

	list := func(query url.Values) []string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?"+query.Encode(), token, nil)
		if status != fiber.StatusOK {
			t.Fatalf("GET ?%s status %d body %s", query.Encode(), status, raw)
		}
		var body struct {
			Data []struct{ Slug string } `json:"data"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, e := range body.Data {
			slugs = append(slugs, e.Slug)
		}
		return slugs
	}
	for name, tt := range map[string]struct {
		query url.Values
		want  string
	}{
		"q percent":         {url.Values{"q": {"% off " + marker}}, one},
		"type":              {url.Values{"q": {marker}, "type": {"page"}}, two},
		"status":            {url.Values{"q": {marker}, "status": {"draft"}}, one},
		"translation group": {url.Values{"translation_group": {group.String()}}, two},
		"combined":          {url.Values{"q": {marker}, "lang": {"en"}, "status": {"published"}}, two},
	} {
		if got := list(tt.query); len(got) != 1 || got[0] != tt.want {
			t.Errorf("%s: slugs = %v, want [%s]", name, got, tt.want)
		}
	}

	for field, query := range map[string]url.Values{
		"translation_group": {"translation_group": {"not-a-uuid"}},
		"status":            {"status": {"gone"}},
		"lang":              {"lang": {"zz"}},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?"+query.Encode(), token, nil)
		var problem struct {
			Errors []struct {
				Field string `json:"field"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(raw, &problem)
		if status != fiber.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != field {
			t.Errorf("bad %s: status %d body %s, want 422 on %s", field, status, raw, field)
		}
	}
}
