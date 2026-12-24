package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
	"gocms/api/internal/releases"
	"gocms/api/internal/testdb"
)

func withPeople(t *testing.T) func(*httpapi.Deps) {
	t.Helper()
	m, err := model.New(model.Type{
		Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar", ListColumns: []string{"title", "starts_on"},
		Fields: []model.Field{
			model.Date("starts_on").Sortable(),
			model.Text("venue"),
			model.Number("budget").AdminOnly().Sortable(),
			model.Media("handout"),
			model.References("speakers", "person"),
		},
	}, model.Type{
		Key: "person", Label: "People", Singular: "person", Plural: "people", Icon: "user", ListColumns: []string{"title"},
	}, model.Type{
		Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "newspaper", ListColumns: []string{"title"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(d *httpapi.Deps) {
		d.ContentModel = m
		d.Store = content.NewStore(d.Pool, &testdb.Notifier{}).WithModel(m)
		d.Releases = releases.NewStore(d.Pool, d.Store)
	}
}

func TestEntryListByCustomFields(t *testing.T) {
	app, pool := newApp(t, withPeople(t))
	const path = "/api/v1/admin/entries"
	ctx := t.Context()
	author, contributor := testdb.User(t, pool, "author"), testdb.User(t, pool, "contributor")
	insert := func(typ, title, status, fields string, by uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, fields, author_id)
			VALUES ($1::uuid, $2, $1::uuid::text, 'en', $1::uuid, $3, $4, $5, $6)`, id, typ, status, title, fields, by); err != nil {
			t.Fatal(err)
		}
		return id
	}
	handout := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
		VALUES ($1, 'handout', 'handout.pdf', 'application/pdf', 1, '', 'live')`, handout); err != nil {
		t.Fatal(err)
	}
	ada, grace := insert("person", "Ada", "published", "{}", author), insert("person", "Grace", "trash", "{}", contributor)
	missing := uuid.New()
	fields := `{"starts_on":"2027-02-01","budget":9,"handout":"` + handout.String() + `","speakers":["` + ada.String() + `","` + grace.String() + `","` + missing.String() + `"]}`
	insert("event", "Late", "draft", fields, contributor)
	insert("event", "Early", "draft", `{"starts_on":"2027-01-01","budget":100}`, contributor)
	insert("event", "Undated", "draft", `{}`, contributor)

	type page struct {
		Data  []content.Entry                   `json:"data"`
		Links map[uuid.UUID]content.LinkedEntry `json:"links"`
		Files map[uuid.UUID]content.LinkedFile  `json:"files"`
	}
	list := func(token, query string) (page, string) {
		t.Helper()
		status, raw := request(t, app, http.MethodGet, path+"?"+query, token, "")
		if status != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, status, raw)
		}
		var p page
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, e := range p.Data {
			titles = append(titles, e.Title)
		}
		return p, strings.Join(titles, " ")
	}

	for query, want := range map[string]string{
		"type=event&sort=fields.starts_on":  "Early Late Undated",
		"type=event&sort=-fields.starts_on": "Late Early Undated",
		"type=event&sort=fields.budget":     "Late Early Undated",
		"type=person&in_trash=false":        "Ada",
		"type=person&in_trash=true":         "Grace",
	} {
		if _, got := list(adminToken, query); got != want {
			t.Errorf("%s lists %q, want %q", query, got, want)
		}
	}
	for query, field := range map[string]string{
		"type=event&sort=fields.venue": "sort", "sort=fields.starts_on": "sort", "type=event&sort=starts_on": "sort", "in_trash=maybe": "in_trash",
	} {
		status, raw := request(t, app, http.MethodGet, path+"?"+query, adminToken, "")
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+field+`"`) {
			t.Errorf("%s = %d %s, want 422 on %s", query, status, raw, field)
		}
	}
	writer := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"),
		auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesEditAny)}})
	if status, raw := request(t, app, http.MethodGet, path+"?type=event&sort=fields.budget", writer, ""); status != http.StatusForbidden || strings.Contains(string(raw), "Late") {
		t.Errorf("sort by an admin-only field without entries:read = %d %s, want 403", status, raw)
	}

	all, _ := list(adminToken, "type=event")
	if got, want := all.Links[ada], (content.LinkedEntry{Title: "Ada", Status: "published", Lang: "en"}); got != want {
		t.Errorf("link to Ada = %+v, want %+v", got, want)
	}
	if all.Links[grace].Status != "trash" {
		t.Errorf("link to an entry in the trash = %+v, want its status", all.Links[grace])
	}
	if _, ok := all.Links[missing]; ok || len(all.Links) != 2 {
		t.Errorf("links = %+v, want none for an entry that does not exist", all.Links)
	}
	if all.Files[handout].Filename != "handout.pdf" {
		t.Errorf("files = %+v, want the name of the handout", all.Files)
	}

	token, _, err := auth.NewStore(pool).CreateToken(ctx, contributor, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	own, _ := list(token, "type=event")
	if got, want := own.Links[ada], (content.LinkedEntry{Restricted: true}); got != want {
		t.Errorf("a contributor's link to another author's entry = %+v, want %+v", got, want)
	}
	if own.Links[grace].Title != "Grace" || own.Files != nil {
		t.Errorf("a contributor gets links %+v and files %+v, want the title of their own entry and no file names", own.Links, own.Files)
	}
}

func TestTranslationsNameEachEntrysType(t *testing.T) {
	app, pool := newApp(t, withPeople(t))
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	author := testdb.User(t, pool, "author")
	group, own := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title, author_id) VALUES
		($1, 'event', 'a', 'de', $3, 'Treffen', $4), ($2, 'post', 'a', 'en', $3, 'Meetup', NULL)`, own, uuid.New(), group, author); err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.NewStore(pool).CreateToken(ctx, author, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/entries/"+own.String()+"/translations", token, "")
	if status != http.StatusOK {
		t.Fatalf("translations = %d %s", status, raw)
	}
	types := map[string]string{}
	for _, item := range tokenData[[]struct {
		Lang string `json:"lang"`
		Type string `json:"type"`
	}](t, raw) {
		types[item.Lang] = item.Type
	}
	if types["de"] != "event" || types["en"] != "post" {
		t.Errorf("types = %v, want event for de and post for en, which another author wrote", types)
	}
	if strings.Contains(string(raw), "Meetup") {
		t.Errorf("another author's title is shown: %s", raw)
	}
}

func TestMediaListByMIMEType(t *testing.T) {
	app, pool, _ := mediaApp(t)
	for name, mime := range map[string]string{"a.png": "image/png", "b.jpg": "image/jpeg", "c.pdf": "application/pdf"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
			VALUES ($1, $2, $2, $3, 1, '', 'live')`, uuid.New(), name, mime); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string][]string{
		"image/*":                  {"a.png", "b.jpg"},
		"image/png":                {"a.png"},
		"application/pdf":          {"c.pdf"},
		"image/jpeg,application/*": {"b.jpg", "c.pdf"},
		"image/gif":                {},
	} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?sort=name&mime="+query, roleToken(t, pool, "author"), "")
		var page struct {
			Data  []media.Item `json:"data"`
			Total int          `json:"total"`
		}
		if err := json.Unmarshal(raw, &page); err != nil || status != http.StatusOK {
			t.Fatalf("mime=%s = %d %s", query, status, raw)
		}
		got := []string{}
		for _, m := range page.Data {
			got = append(got, m.Filename)
		}
		if !slices.Equal(got, want) || page.Total != len(want) {
			t.Errorf("mime=%s lists %v (total %d), want %v", query, got, page.Total, want)
		}
	}
	for _, query := range []string{"image/%25", "%ff", "%00", "png", "image/png,", strings.Repeat("image/png,", 50) + "image/png"} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?mime="+query, roleToken(t, pool, "author"), "")
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"mime"`) {
			t.Errorf("mime=%.30s = %d %s, want 422 for mime", query, status, raw)
		}
	}
}
