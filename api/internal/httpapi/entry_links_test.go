package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func entryLinkingTo(t *testing.T, pool *pgxpool.Pool, slug string, by uuid.UUID, hrefs ...string) uuid.UUID {
	t.Helper()
	id := linkedEntry(t, pool, slug, "published", by)
	var blocks []string
	for _, h := range hrefs {
		blocks = append(blocks, fmt.Sprintf(`{"_type":"button","text":"Go","href":%q}`, h))
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET slug = $2, body = $3 WHERE id = $1`, id, slug, `[`+strings.Join(blocks, ",")+`]`); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEntryLinksAndReferences(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = "https://site.test" })
	mine, writer := testdb.User(t, pool, "author"), testdb.User(t, pool, "author")
	target := entryLinkingTo(t, pool, "target", mine)
	source := entryLinkingTo(t, pool, "source", writer, "/blog/target/", "https://site.test/blog/target/", "https://other.test/")
	for i := range 101 {
		entryLinkingTo(t, pool, fmt.Sprintf("more-%d", i), writer, "/blog/target/")
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO menus (id, location, lang, name) VALUES ($1, 'main', 'en', 'Main menu')`, target); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO menu_items (id, menu_id, position, label, kind, entry_id) VALUES ($1, $1, 0, 'T', 'entry', $1)`, target); err != nil {
		t.Fatal(err)
	}
	author, _, err := auth.NewStore(pool).CreateToken(t.Context(), mine, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	links, references := "/api/v1/admin/entries/"+source.String()+"/links", "/api/v1/admin/entries/"+target.String()+"/references"

	var outgoing content.EntryLinkPage
	status, raw := request(t, app, http.MethodGet, links, adminToken, "")
	if err := json.Unmarshal(raw, &outgoing); status != http.StatusOK || err != nil || outgoing.Total != 3 || len(outgoing.Data) != 3 {
		t.Fatalf("links = %d %s", status, raw)
	}
	if l := outgoing.Data[1]; l.State != "published" || l.Path != "/blog/target/" || l.Title != "target" || l.Text != "Go" {
		t.Errorf("a link with the site's own host = %+v, want the target", l)
	}
	if l := outgoing.Data[2]; l.State != "external" {
		t.Errorf("a link to another host = %+v", l)
	}
	if !strings.Contains(string(raw), `"complete":false`) {
		t.Errorf("links before the index job ran = %s, want complete false", raw)
	}

	read := func(path, token string) content.ReferencePage {
		t.Helper()
		var page content.ReferencePage
		status, raw := request(t, app, http.MethodGet, path, token, "")
		if err := json.Unmarshal(raw, &page); status != http.StatusOK || err != nil {
			t.Fatalf("%s = %d %s", path, status, raw)
		}
		return page
	}
	if p := read(references, adminToken); p.Total != 103 || len(p.Data) != 50 || p.Data[0].Kind != "menu" || p.Data[0].Title != "Main menu" {
		t.Errorf("references = total %d, %d rows, first %+v; want 103, 50 and the menu", p.Total, len(p.Data), p.Data[0])
	}
	if p := read(references+"?limit=500", adminToken); len(p.Data) != 100 {
		t.Errorf("references with limit 500 = %d rows, want 100", len(p.Data))
	}
	if p := read(references+"?limit=100&offset=100", adminToken); len(p.Data) != 3 {
		t.Errorf("the last page = %d rows, want 3", len(p.Data))
	}
	if p := read(references, author); len(p.Data) != 0 || p.Total != 0 || p.RestrictedEntries != 102 || p.RestrictedMenus != 1 {
		t.Errorf("an author gets %+v, want counts of 102 entries and 1 menu", p)
	}

	noMenus := issue(t, auth.NewStore(pool), testdb.User(t, pool, "administrator"), auth.NewToken{Name: "entries", Scopes: []string{string(auth.CapEntriesRead), string(auth.CapEntriesEditAny)}})
	if p := read(references, noMenus); p.Total != 102 || p.RestrictedMenus != 1 {
		t.Errorf("a token without menus:manage gets total %d and %d restricted menus, want 102 and 1", p.Total, p.RestrictedMenus)
	}
	noRead := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesEditAny)}})
	for _, tc := range []struct {
		name, path, token string
		want              int
	}{
		{"links without a session", links, "", http.StatusUnauthorized},
		{"references without a session", references, "", http.StatusUnauthorized},
		{"links of another author's entry", links, author, http.StatusForbidden},
		{"references of another author's entry", strings.Replace(references, target.String(), source.String(), 1), author, http.StatusForbidden},
		{"links for a token without entries:read", links, noRead, http.StatusForbidden},
		{"references for a token without entries:read", references, noRead, http.StatusForbidden},
		{"links of an unknown entry", strings.Replace(links, source.String(), uuid.NewString(), 1), adminToken, http.StatusNotFound},
		{"references of an unknown entry", strings.Replace(references, target.String(), uuid.NewString(), 1), adminToken, http.StatusNotFound},
		{"links with a bad offset", links + "?offset=-1", adminToken, http.StatusBadRequest},
		{"references with a bad limit", references + "?limit=x", adminToken, http.StatusBadRequest},
	} {
		if status, raw := request(t, app, http.MethodGet, tc.path, tc.token, ""); status != tc.want || strings.Contains(string(raw), "more-") {
			t.Errorf("%s = %d %s, want %d", tc.name, status, raw, tc.want)
		}
	}
}

func TestReferencesThatTakeTooLong(t *testing.T) {
	app, pool := newApp(t)
	target := entryLinkingTo(t, pool, "target", testdb.User(t, pool, "author"))
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	// Only the query that finds the references reads the menus.
	if _, err := tx.Exec(t.Context(), `LOCK TABLE menus IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/admin/entries/"+target.String()+"/references", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res, err := app.Test(req, fiber.TestConfig{Timeout: 3 * content.ListTimeout})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") == "" {
		t.Errorf("references under a held lock = %d, Retry-After %q; want 503 and a time", res.StatusCode, res.Header.Get("Retry-After"))
	}
}

func TestLinkTarget(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = "https://site.test" })
	mine, other := testdb.User(t, pool, "author"), testdb.User(t, pool, "author")
	id := entryLinkingTo(t, pool, "open", other)
	secret := entryLinkingTo(t, pool, "secret-plan", other)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = 'draft' WHERE id = $1`, secret); err != nil {
		t.Fatal(err)
	}
	author, _, err := auth.NewStore(pool).CreateToken(t.Context(), mine, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	ownOnly := issue(t, auth.NewStore(pool), testdb.User(t, pool, "administrator"), auth.NewToken{Name: "reader", Scopes: []string{string(auth.CapEntriesRead)}})
	noRead := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesEditAny)}})
	const path = "/api/v1/admin/entries/link-target?href="
	notPublic := `{"data":{"href":"/blog/secret-plan/","state":"not_public","restricted":true}}`
	for _, tc := range []struct {
		name, query, token string
		status             int
		want               string
	}{
		{"an entry", "/blog/open/", adminToken, http.StatusOK, `{"data":{"href":"/blog/open/","state":"published","path":"/blog/open/","entry_id":"` + id.String() + `","title":"open","type":"post","lang":"en"}}`},
		{"the site's own host", url.QueryEscape("https://site.test/blog/open/?a=1"), adminToken, http.StatusOK, `"state":"published"`},
		{"another site", url.QueryEscape("https://other.test/blog/open/"), adminToken, http.StatusOK, `{"data":{"href":"https://other.test/blog/open/","state":"external"}}`},
		{"no entry", "/nothing/", adminToken, http.StatusOK, `{"data":{"href":"/nothing/","state":"no_entry"}}`},
		{"another's published entry for an author", "/blog/open/", author, http.StatusOK, `{"data":{"href":"/blog/open/","state":"published","path":"/blog/open/","restricted":true}}`},
		{"another's draft for an author", "/blog/secret-plan/", author, http.StatusOK, notPublic},
		{"another's draft for a token without entries:edit_any", "/blog/secret-plan/", ownOnly, http.StatusOK, notPublic},
		{"without a session", "/blog/open/", "", http.StatusUnauthorized, ""},
		{"a token without entries:read", "/blog/open/", noRead, http.StatusForbidden, ""},
		{"no address", "", adminToken, http.StatusUnprocessableEntity, `"href"`},
		{"the longest address", "/" + strings.Repeat("a", 2047), adminToken, http.StatusOK, `"state":"no_entry"`},
		{"bytes that are not UTF-8", "/%ff/", adminToken, http.StatusUnprocessableEntity, `"href"`},
		{"a NUL", "/a%00b/", adminToken, http.StatusUnprocessableEntity, `"href"`},
		{"a longer address", "/" + strings.Repeat("a", 2048), adminToken, http.StatusUnprocessableEntity, `"href"`},
	} {
		status, raw := request(t, app, http.MethodGet, path+tc.query, tc.token, "")
		if status != tc.status || !strings.Contains(string(raw), tc.want) {
			t.Errorf("%s = %d %s, want %d %s", tc.name, status, raw, tc.status, tc.want)
		}
	}
}
