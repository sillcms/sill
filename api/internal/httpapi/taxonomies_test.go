package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/model"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// taxonomySite is the API of a site whose code declares the taxonomies it was
// started with.
type taxonomySite struct {
	*testing.T
	app   *fiber.App
	pool  *pgxpool.Pool
	token string
}

func startSite(t *testing.T, pool *pgxpool.Pool, taxonomies ...model.Taxonomy) taxonomySite {
	t.Helper()
	m := testdb.TaxonomyModel(t, taxonomies...)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.ContentModel = m
		d.Store.WithModel(m)
		d.Terms.WithModel(m)
	})
	return taxonomySite{T: t, app: app, pool: pool, token: adminToken}
}

type termRow struct {
	ID       string  `json:"id"`
	Taxonomy string  `json:"taxonomy"`
	Slug     string  `json:"slug"`
	ParentID *string `json:"parent_id"`
	Count    int     `json:"count"`
	Entries  int     `json:"entry_count"`
}

type answer struct {
	Data     json.RawMessage `json:"data"`
	Version  string          `json:"version"`
	Redirect *struct {
		SourcePath string `json:"source_path"`
		Target     string `json:"target"`
	} `json:"redirect"`
	Errors []struct {
		Field string `json:"field"`
	} `json:"errors"`
	raw string
}

func (a answer) refusedField() string {
	if len(a.Errors) != 1 {
		return ""
	}
	return a.Errors[0].Field
}

func (a answer) rows(t *testing.T) []termRow {
	t.Helper()
	var rows []termRow
	if err := json.Unmarshal(a.Data, &rows); err != nil {
		t.Fatalf("%v in %s", err, a.raw)
	}
	return rows
}

func (a answer) slugs(t *testing.T) string {
	t.Helper()
	var slugs []string
	for _, row := range a.rows(t) {
		slugs = append(slugs, row.Slug)
	}
	return strings.Join(slugs, " ")
}

func (a answer) id(t *testing.T) string {
	t.Helper()
	var row termRow
	if err := json.Unmarshal(a.Data, &row); err != nil {
		t.Fatalf("%v in %s", err, a.raw)
	}
	return row.ID
}

// as sends a request with token and fails the test on any status but want.
func (s taxonomySite) as(token, method, path string, body any, want int) answer {
	s.Helper()
	raw := ""
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			s.Fatal(err)
		}
		raw = string(encoded)
	}
	status, out := request(s.T, s.app, method, path, token, raw)
	if status != want {
		s.Fatalf("%s %s %s = %d %s, want %d", method, path, raw, status, out, want)
	}
	a := answer{raw: string(out)}
	if len(out) > 0 {
		if err := json.Unmarshal(out, &a); err != nil {
			s.Fatalf("%s %s = %s: %v", method, path, out, err)
		}
	}
	return a
}

func (s taxonomySite) admin(method, path string, body any, want int) answer {
	s.Helper()
	return s.as(s.token, method, "/api/v1/admin"+path, body, want)
}

func (s taxonomySite) public(path string, want int) answer {
	s.Helper()
	return s.as("", http.MethodGet, "/api/public/v1"+path, nil, want)
}

func (s taxonomySite) term(taxonomy, slug string) string {
	s.Helper()
	return s.admin(http.MethodPost, "/terms", map[string]any{"taxonomy": taxonomy, "lang": "en", "slug": slug, "name": slug}, http.StatusCreated).id(s.T)
}

func (s taxonomySite) entry(typ, slug, status string) string {
	s.Helper()
	id := s.admin(http.MethodPost, "/entries", map[string]any{"type": typ, "lang": "en", "slug": slug, "title": slug}, http.StatusCreated).id(s.T)
	if status != "draft" {
		s.admin(http.MethodPost, "/entries/"+id+"/status", map[string]any{"status": status}, http.StatusOK)
	}
	return id
}

func (s taxonomySite) setTerms(entry string, ids ...string) answer {
	s.Helper()
	return s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": append([]string{}, ids...)}, http.StatusOK)
}

func (s taxonomySite) redirects() string {
	s.Helper()
	var list []struct {
		SourcePath string `json:"source_path"`
		Target     string `json:"target"`
	}
	if err := json.Unmarshal(s.admin(http.MethodGet, "/redirects", nil, http.StatusOK).Data, &list); err != nil {
		s.Fatal(err)
	}
	out := []string{}
	for _, r := range list {
		out = append(out, r.SourcePath+" > "+r.Target)
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func (s taxonomySite) equal(what, got, want string) {
	s.Helper()
	if got != want {
		s.Errorf("%s = %q, want %q", what, got, want)
	}
}

func TestContentModelListsTaxonomies(t *testing.T) {
	app, pool := newApp(t)
	for _, path := range []string{"/api/v1/admin/content-model", "/api/public/v1/content-model"} {
		if _, body := request(t, app, http.MethodGet, path, adminToken, ""); !strings.Contains(string(body), `"taxonomies":[]`) {
			t.Errorf("%s = %s, want an empty list of taxonomies", path, body)
		}
	}
	s := startSite(t, pool, testdb.Topic)
	for _, a := range []answer{s.admin(http.MethodGet, "/content-model", nil, http.StatusOK), s.public("/content-model", http.StatusOK)} {
		if !strings.Contains(a.raw, `"taxonomies":[{"key":"topic"`) {
			t.Errorf("content model = %s, want the topic taxonomy", a.raw)
		}
	}
}

func TestDeclaredTaxonomyTermRoutes(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic, testdb.Series)
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO languages (code, name, url_prefix, is_default, active) VALUES ('de', 'Deutsch', 'de', false, true) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), `DELETE FROM terms`); err != nil {
			t.Errorf("remove terms: %v", err)
		}
		testdb.RemoveLanguages(t, s.pool, "de")
	})
	climate := s.term("topic", "climate")
	s.equal("the topics", s.admin(http.MethodGet, "/terms?taxonomy=topic", nil, http.StatusOK).slugs(t), "climate")
	s.admin(http.MethodGet, "/terms/"+climate, nil, http.StatusOK)

	energy := s.admin(http.MethodPost, "/terms", map[string]any{"taxonomy": "topic", "lang": "en", "slug": "energy", "name": "Energy", "parent_id": climate}, http.StatusCreated)
	if !strings.Contains(energy.raw, `"parent_id":"`+climate+`"`) {
		t.Errorf("created topic = %s, want its parent", energy.raw)
	}
	flat := s.term("series", "summer")
	for method, path := range map[string]string{http.MethodPost: "/terms", http.MethodPut: "/terms/" + flat} {
		a := s.admin(method, path, map[string]any{"taxonomy": "series", "lang": "en", "slug": "winter", "name": "Winter", "parent_id": flat}, http.StatusUnprocessableEntity)
		s.equal("the refused field", a.refusedField(), "parent_id")
	}
	// Tags are shown flat, but have always taken a parent.
	tag := s.term("tag", "go")
	s.admin(http.MethodPost, "/terms", map[string]any{"taxonomy": "tag", "lang": "en", "slug": "generics", "name": "Generics", "parent_id": tag}, http.StatusCreated)

	s.admin(http.MethodPost, "/terms/move", map[string]any{"term_ids": []string{energy.id(t), climate}}, http.StatusNoContent)
	s.equal("the topics in their new order", s.admin(http.MethodGet, "/terms?taxonomy=topic", nil, http.StatusOK).slugs(t), "energy climate")
	translated := s.admin(http.MethodPost, "/terms/bulk-translate", map[string]any{"term_ids": []string{energy.id(t), climate}, "lang": "de"}, http.StatusOK)
	if rows := translated.rows(t); len(rows) != 2 || rows[0].Taxonomy != "topic" {
		t.Errorf("translated topics = %s, want both", translated.raw)
	}
	s.admin(http.MethodPost, "/terms/"+energy.id(t)+"/merge", map[string]any{"into_id": climate}, http.StatusOK)
	s.admin(http.MethodDelete, "/terms/"+climate, nil, http.StatusNoContent)
	s.admin(http.MethodPost, "/terms/bulk-delete", map[string]any{"term_ids": []string{s.term("topic", "one"), s.term("topic", "two")}}, http.StatusNoContent)
	s.equal("the English topics", s.admin(http.MethodGet, "/terms?taxonomy=topic&lang=en", nil, http.StatusOK).slugs(t), "")
}

func TestUndeclaredTaxonomyIsRefused(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic)
	nope := map[string]any{"taxonomy": "nope", "lang": "en", "slug": "x", "name": "X"}
	for _, a := range []answer{
		s.admin(http.MethodPost, "/terms", nope, http.StatusUnprocessableEntity),
		s.admin(http.MethodGet, "/terms?taxonomy=nope", nil, http.StatusUnprocessableEntity),
		s.public("/terms?lang=en&taxonomy=nope", http.StatusUnprocessableEntity),
	} {
		if !strings.Contains(a.raw, "taxonomy must be category, tag or topic") {
			t.Errorf("answer = %s, want the taxonomies to choose from", a.raw)
		}
	}
	s.public("/terms/nope/en/x", http.StatusNotFound)
	s.public("/terms/nope/en/x/entries", http.StatusNotFound)
}

func TestAssigningTermsFollowsTheEntryType(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic)
	topic, category := s.term("topic", "climate"), s.term("category", "news")
	for _, typ := range []string{"post", "event"} {
		s.equal("the terms of a "+typ, s.setTerms(s.entry(typ, "an-"+typ, "draft"), topic).slugs(t), "climate")
	}
	page := s.entry("page", "about", "draft")
	s.setTerms(page, category)
	refused := s.admin(http.MethodPut, "/entries/"+page+"/terms", map[string]any{"term_ids": []string{topic}}, http.StatusUnprocessableEntity)
	s.equal("the refused field", refused.refusedField(), "term_ids")
	s.equal("the page's terms", s.admin(http.MethodGet, "/entries/"+page+"/terms", nil, http.StatusOK).slugs(t), "news")
}

func TestTaxonomyTermsNeedTheSamePermissions(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic)
	store := auth.NewStore(s.pool)
	token := func(role auth.Role, scopes ...string) string {
		t.Helper()
		plain, _, err := store.IssueToken(t.Context(), testdb.User(t, s.pool, string(role)), auth.Credential{}, auth.NewToken{Name: "test", Scopes: scopes})
		if err != nil {
			t.Fatal(err)
		}
		return plain
	}
	author := token(auth.RoleAuthor)
	topic, entry := s.term("topic", "climate"), s.entry("post", "someone-elses", "draft")
	input := map[string]any{"taxonomy": "topic", "lang": "en", "slug": "new", "name": "New"}
	s.as(author, http.MethodPost, "/api/v1/admin/terms", input, http.StatusForbidden)
	s.as(token(auth.RoleEditor, string(auth.CapEntriesRead), string(auth.CapEntriesEditOwn)), http.MethodPost, "/api/v1/admin/terms", input, http.StatusForbidden)
	s.as(token(auth.RoleEditor, string(auth.CapTermsManage)), http.MethodPost, "/api/v1/admin/terms", input, http.StatusCreated)
	s.as(author, http.MethodPut, "/api/v1/admin/entries/"+entry+"/terms", map[string]any{"term_ids": []string{topic}}, http.StatusForbidden)
}

func TestPublicAPIServesDeclaredTaxonomies(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic, testdb.Series)
	topic, series := s.term("topic", "climate"), s.term("series", "summer")
	s.setTerms(s.entry("post", "live", "published"), topic, series)
	s.setTerms(s.entry("post", "hidden", "draft"), topic)

	entry := s.public("/entries/post/en/live", http.StatusOK)
	for _, want := range []string{`"taxonomy":"topic","slug":"climate"`, `"taxonomy":"series","slug":"summer"`} {
		if !strings.Contains(entry.raw, want) {
			t.Errorf("public entry = %s, want %s in its terms", entry.raw, want)
		}
	}
	rows := s.public("/terms?lang=en&taxonomy=topic", http.StatusOK).rows(t)
	if len(rows) != 1 || rows[0].Count != 1 {
		t.Errorf("public topics = %+v, want one with one entry", rows)
	}
	s.equal("the topic's entries", s.public("/terms/topic/en/climate/entries", http.StatusOK).slugs(t), "live")
	// A taxonomy without archives is in the API too.
	s.equal("the series' entries", s.public("/terms/series/en/summer/entries", http.StatusOK).slugs(t), "live")
	s.public("/terms/series/en/summer", http.StatusOK)
}

func TestTaxonomyTermRedirects(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic, testdb.Series)
	rename := func(taxonomy, id, slug string) answer {
		return s.admin(http.MethodPut, "/terms/"+id, map[string]any{"taxonomy": taxonomy, "lang": "en", "slug": slug, "name": slug}, http.StatusOK)
	}
	series := s.term("series", "summer")
	if a := rename("series", series, "winter"); a.Redirect != nil {
		t.Errorf("renaming a term without an archive returned the redirect %+v, want null", a.Redirect)
	}
	into := s.term("series", "autumn")
	if a := s.admin(http.MethodPost, "/terms/"+series+"/merge", map[string]any{"into_id": into}, http.StatusOK); !strings.Contains(a.raw, `"redirect":null`) {
		t.Errorf("merging terms without archives = %s, want a null redirect", a.raw)
	}
	s.admin(http.MethodDelete, "/terms/"+into, nil, http.StatusNoContent)
	s.equal("the redirects of a taxonomy without archives", s.redirects(), "")

	topic := s.term("topic", "climate")
	a := rename("topic", topic, "climate-policy")
	if a.Redirect == nil || a.Redirect.SourcePath != "/topics/climate/" || a.Redirect.Target != "/topics/climate-policy/" {
		t.Errorf("redirect of the rename = %+v, want /topics/climate/ to /topics/climate-policy/", a.Redirect)
	}
	s.admin(http.MethodDelete, "/terms/"+topic, nil, http.StatusNoContent)
	s.equal("the redirects after the delete", s.redirects(), strings.Join([]string{
		"/topics/climate-policy/ > /blog/", "/topics/climate-policy/page/1/ > /blog/", "/topics/climate/ > /blog/", "/topics/climate/page/1/ > /blog/",
	}, "\n"))
}

func TestRemovedTaxonomyHidesItsTermsUntilItIsBack(t *testing.T) {
	pool := testdb.Open(t)
	s := startSite(t, pool, testdb.Topic)
	topic, category, tag := s.term("topic", "climate"), s.term("category", "news"), s.term("tag", "go")
	entry := s.entry("post", "live", "published")
	s.setTerms(entry, topic, category)

	s = startSite(t, pool)
	for _, path := range []string{"/terms", "/terms?unused=true"} {
		if got := s.admin(http.MethodGet, path, nil, http.StatusOK); strings.Contains(got.raw, "climate") {
			t.Errorf("admin %s = %s, want no topic", path, got.raw)
		}
	}
	s.admin(http.MethodGet, "/terms?taxonomy=topic", nil, http.StatusUnprocessableEntity)
	s.admin(http.MethodGet, "/terms/"+topic, nil, http.StatusNotFound)
	s.admin(http.MethodPut, "/terms/"+topic, map[string]any{"taxonomy": "category", "lang": "en", "slug": "climate", "name": "Climate"}, http.StatusNotFound)
	s.admin(http.MethodDelete, "/terms/"+topic, nil, http.StatusNotFound)
	s.admin(http.MethodPost, "/terms/bulk-delete", map[string]any{"term_ids": []string{topic}}, http.StatusUnprocessableEntity)
	s.admin(http.MethodPost, "/terms/move", map[string]any{"term_ids": []string{topic}}, http.StatusUnprocessableEntity)
	s.admin(http.MethodPost, "/terms/bulk-translate", map[string]any{"term_ids": []string{topic}, "lang": "en"}, http.StatusUnprocessableEntity)
	s.admin(http.MethodPost, "/terms/"+topic+"/merge", map[string]any{"into_id": category}, http.StatusNotFound)
	s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{topic}}, http.StatusUnprocessableEntity)
	s.public("/terms/topic/en/climate", http.StatusNotFound)
	s.public("/terms/topic/en/climate/entries", http.StatusNotFound)
	for _, path := range []string{"/terms?lang=en", "/entries/post/en/live", "/entries?lang=en&type=post"} {
		if got := s.public(path, http.StatusOK); strings.Contains(got.raw, "climate") {
			t.Errorf("public %s = %s, want no topic", path, got.raw)
		}
	}

	read := s.admin(http.MethodGet, "/entries/"+entry+"/terms", nil, http.StatusOK)
	s.equal("the entry's terms", read.slugs(t), "news")
	saved := s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{tag}, "version": read.Version}, http.StatusOK)
	s.equal("the entry's terms after a save", saved.slugs(t), "go")
	s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{tag, category}, "version": saved.Version}, http.StatusOK)

	s = startSite(t, pool, testdb.Topic)
	s.equal("the entry's terms once the taxonomy is back", s.admin(http.MethodGet, "/entries/"+entry+"/terms", nil, http.StatusOK).slugs(t), "news go climate")
	s.equal("the topic's entries", s.public("/terms/topic/en/climate/entries", http.StatusOK).slugs(t), "live")
}

func TestEntryTypeChangeHidesTermsTheTypeDoesNotCover(t *testing.T) {
	s := startSite(t, testdb.Open(t), testdb.Topic)
	topic, tag := s.term("topic", "climate"), s.term("tag", "go")
	entry := s.entry("event", "launch", "published")
	s.setTerms(entry, topic)
	store := content.NewStore(s.pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	id, editor := uuid.MustParse(entry), &auth.User{ID: testdb.User(t, s.pool, "administrator"), Role: auth.RoleAdministrator}
	save := func(typ string, publish bool) {
		t.Helper()
		saved, err := store.Save(t.Context(), id, content.Input{Type: typ, Lang: "en", Slug: "launch", Title: "Launch"}, editor, content.SaveOptions{})
		if err == nil && publish {
			_, err = store.PublishDraft(t.Context(), id, saved.Version, editor)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	counts := func(name string, want int) {
		t.Helper()
		listed := s.admin(http.MethodGet, "/terms?taxonomy=topic", nil, http.StatusOK).rows(t)
		open := s.public("/terms?lang=en&taxonomy=topic", http.StatusOK).rows(t)
		var archive struct {
			Data []termRow
			Term termRow
		}
		if err := json.Unmarshal([]byte(s.public("/terms/topic/en/climate/entries", http.StatusOK).raw), &archive); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(listed[0].Entries, open[0].Count, archive.Term.Count, len(archive.Data)); got != fmt.Sprint(want, want, want, want) {
			t.Errorf("%s: admin count, public count, archive count and archive entries = %s, want %d each", name, got, want)
		}
	}
	shown := func(name, want string) answer {
		t.Helper()
		a := s.admin(http.MethodGet, "/entries/"+entry+"/terms", nil, http.StatusOK)
		s.equal(name, a.slugs(t), want)
		return a
	}
	counts("as an event", 1)

	save("page", false)
	read := shown("terms while the draft is a page", "")
	counts("while the draft is a page", 1)
	s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{topic}}, http.StatusUnprocessableEntity)
	s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{tag}, "version": read.Version}, http.StatusOK)

	save("page", true)
	shown("terms as a page", "go")
	counts("as a page", 0)

	save("event", true)
	shown("terms as an event again", "go climate")
	counts("as an event again", 1)
}

// While the site requires approval a term change waits in the working draft,
// whose whole term set replaces the entry's when it is published.
func TestTermChangeInADraftKeepsHiddenTerms(t *testing.T) {
	pool := testdb.Open(t)
	s := startSite(t, pool, testdb.Topic)
	topic, tag := s.term("topic", "climate"), s.term("tag", "go")
	entry := s.entry("post", "live", "published")
	s.setTerms(entry, topic)
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true) ON CONFLICT (id) DO UPDATE SET require_approval = true`); err != nil {
		t.Fatal(err)
	}

	s = startSite(t, pool)
	first := s.setTerms(entry, tag)
	s.equal("the draft's terms", first.slugs(t), "go")
	s.admin(http.MethodPut, "/entries/"+entry+"/terms", map[string]any{"term_ids": []string{}, "version": first.Version}, http.StatusOK)

	m := testdb.TaxonomyModel(t, testdb.Topic)
	store := content.NewStore(pool, &testdb.Notifier{}).WithModel(m)
	id := uuid.MustParse(entry)
	before, err := store.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishDraftOverridingApproval(t.Context(), id, before.Version, &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}); err != nil {
		t.Fatal(err)
	}
	list, err := terms.NewStore(pool, &testdb.Notifier{}).WithModel(m).EntryTerms(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Slug != "climate" {
		t.Errorf("terms after the draft is published = %+v, want the topic", list)
	}
}
