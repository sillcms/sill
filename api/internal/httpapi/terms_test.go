package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func termSlug(prefix string) string {
	return prefix + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func TestTermAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	author, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create author: %v", err)
	}
	authorToken, _, err := authStore.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatalf("create author token: %v", err)
	}
	public := ""
	slug := termSlug("api-category")
	createBody := map[string]any{
		"taxonomy": "category", "lang": "en", "slug": slug,
		"name": "API category", "description": "Created through the API",
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", authorToken, createBody)
	if status != fiber.StatusForbidden {
		t.Fatalf("author create term status = %d body %s, want 403", status, raw)
	}
	invalid := map[string]any{"taxonomy": "category", "lang": "en", "slug": "Bad_Slug", "name": "Bad"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, invalid)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("invalid term status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, createBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create term status = %d body %s, want 201", status, raw)
	}
	term := decodeData[terms.Term](t, raw)
	if term.Slug != slug || term.Taxonomy != "category" {
		t.Fatalf("created term = %+v", term)
	}

	updateBody := createBody
	updateBody["name"] = "Renamed API category"
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+term.ID.String(), editorToken, updateBody)
	if status != fiber.StatusOK {
		t.Fatalf("update term status = %d body %s, want 200", status, raw)
	}
	term = decodeData[terms.Term](t, raw)
	if term.Name != "Renamed API category" {
		t.Fatalf("updated term name = %q", term.Name)
	}

	entryBody := map[string]any{"type": "post", "slug": termSlug("api-entry"), "lang": "en", "title": "Term API entry"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editorToken, entryBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create entry status = %d body %s, want 201", status, raw)
	}
	entry := decodeData[content.Entry](t, raw)

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{term.ID.String()}})
	if status != fiber.StatusOK {
		t.Fatalf("assign terms status = %d body %s, want 200", status, raw)
	}
	assigned := decodeData[[]terms.Term](t, raw)
	if len(assigned) != 1 || assigned[0].ID != term.ID {
		t.Fatalf("assigned terms = %+v, want %s", assigned, term.ID)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+entry.ID.String()+"/status", editorToken,
		map[string]any{"status": "published"})
	if status != fiber.StatusOK {
		t.Fatalf("publish entry status = %d body %s, want 200", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms?taxonomy=category&lang=en", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public terms status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]terms.CountedTerm](t, raw)
	var counted *terms.CountedTerm
	for i := range list {
		if list[i].ID == term.ID {
			counted = &list[i]
		}
	}
	if counted == nil {
		t.Fatal("created term missing from public list")
	}
	if counted.Count != 1 {
		t.Fatalf("public term count = %d, want 1", counted.Count)
	}

	termPath := "/api/public/v1/terms/category/en/" + term.Slug
	status, raw = apiRequest(t, app, http.MethodGet, termPath, public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public term detail status = %d body %s, want 200", status, raw)
	}
	detail := decodeData[terms.Term](t, raw)
	if detail.ID != term.ID {
		t.Fatalf("public detail id = %s, want %s", detail.ID, term.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, termPath+"/entries", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public term entries status = %d body %s, want 200", status, raw)
	}
	entries := decodeData[[]content.Entry](t, raw)
	if len(entries) != 1 || entries[0].ID != entry.ID {
		t.Fatalf("public term entries = %+v, want entry %s", entries, entry.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/en/"+entry.Slug, public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public entry status = %d body %s, want 200", status, raw)
	}
	var payload struct {
		Data struct {
			Terms []terms.Summary `json:"terms"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode public entry: %v", err)
	}
	if len(payload.Data.Terms) != 1 || payload.Data.Terms[0].ID != term.ID || payload.Data.Terms[0].Slug != term.Slug || payload.Data.Terms[0].Name != term.Name {
		t.Fatalf("public entry terms = %+v, want term %s", payload.Data.Terms, term.ID)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	germanBody := map[string]any{"taxonomy": "tag", "lang": "de", "slug": termSlug("german"), "name": "German"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, germanBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create german term status = %d body %s, want 201", status, raw)
	}
	german := decodeData[terms.Term](t, raw)
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{german.ID.String()}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("language mismatch status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{uuid.NewString()}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("unknown term status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodDelete, "/api/v1/admin/terms/"+term.ID.String(), editorToken, nil)
	if status != fiber.StatusNoContent {
		t.Fatalf("delete term status = %d body %s, want 204", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken, nil)
	if status != fiber.StatusOK {
		t.Fatalf("entry terms after delete status = %d body %s, want 200", status, raw)
	}
	assigned = decodeData[[]terms.Term](t, raw)
	if len(assigned) != 0 {
		t.Fatalf("entry terms after delete = %+v, want none", assigned)
	}
}

func TestTermSearchAppearance(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}

	slug := termSlug("appearance-tag")
	body := map[string]any{
		"taxonomy": "tag", "lang": "en", "slug": slug, "name": "Appearance",
		"seo": map[string]any{"title": "Own title", "description": "  ", "robots": "NoIndex, follow"},
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", token, body)
	if status != fiber.StatusCreated {
		t.Fatalf("create term status = %d body %s, want 201", status, raw)
	}
	created := decodeData[terms.TermDetail](t, raw)
	want := terms.SearchAppearance{OwnTitle: true, OwnDescription: false, Noindex: true}
	if created.SearchAppearance != want {
		t.Fatalf("created search_appearance = %+v, want %+v", created.SearchAppearance, want)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms/"+created.ID.String(), token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("get term status = %d body %s, want 200", status, raw)
	}
	got := decodeData[terms.TermDetail](t, raw)
	if got.ID != created.ID || got.SearchAppearance != want {
		t.Fatalf("get term = %+v, want id %s with %+v", got, created.ID, want)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms/"+uuid.NewString(), token, nil)
	if status != fiber.StatusNotFound {
		t.Fatalf("get missing term status = %d body %s, want 404", status, raw)
	}

	body["seo"] = map[string]any{"description": "Own description"}
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+created.ID.String(), token, body)
	if status != fiber.StatusOK {
		t.Fatalf("update term status = %d body %s, want 200", status, raw)
	}
	updated := decodeData[terms.TermDetail](t, raw)
	want = terms.SearchAppearance{OwnDescription: true}
	if updated.SearchAppearance != want {
		t.Fatalf("updated search_appearance = %+v, want %+v", updated.SearchAppearance, want)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms?taxonomy=tag&lang=en&limit=100", token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("list terms status = %d body %s, want 200", status, raw)
	}
	found := false
	for _, term := range decodeData[[]terms.AdminTerm](t, raw) {
		if term.ID == created.ID {
			found = true
			if term.SearchAppearance != want {
				t.Fatalf("listed search_appearance = %+v, want %+v", term.SearchAppearance, want)
			}
		}
	}
	if !found {
		t.Fatalf("term %s missing from list %s", created.ID, raw)
	}

	body["seo"] = map[string]any{"robots": true}
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+created.ID.String(), token, body)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("boolean seo robots status = %d body %s, want 422", status, raw)
	}

	// Rows saved before robots was validated can still hold a non-string value.
	if _, err := pool.Exec(ctx, `UPDATE terms SET seo = '{"title":"Legacy","robots":true}' WHERE id = $1`, created.ID); err != nil {
		t.Fatalf("store legacy seo: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/terms/"+created.ID.String(), token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("get legacy term status = %d body %s, want 200", status, raw)
	}
	want = terms.SearchAppearance{OwnTitle: true}
	if got := decodeData[terms.TermDetail](t, raw).SearchAppearance; got != want {
		t.Fatalf("legacy search_appearance = %+v, want %+v", got, want)
	}
}

func TestTermSEORoundTrip(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}

	slug := termSlug("seo-term")
	body := map[string]any{
		"taxonomy": "category", "lang": "en", "slug": slug, "name": "SEO term",
		"seo": map[string]any{"title": "Search title", "description": "Search description"},
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", token, body)
	if status != fiber.StatusCreated {
		t.Fatalf("create term with seo status = %d body %s, want 201", status, raw)
	}
	var created struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode created term: %v", err)
	}
	seo, _ := created.Data["seo"].(map[string]any)
	if seo["title"] != "Search title" || seo["description"] != "Search description" {
		t.Fatalf("created seo = %#v", created.Data["seo"])
	}
	id, _ := created.Data["id"].(string)

	body["seo"] = map[string]any{"title": "Changed title", "description": "Changed description"}
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+id, token, body)
	if status != fiber.StatusOK {
		t.Fatalf("update term seo status = %d body %s, want 200", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/category/en/"+slug, "public-token-123456", nil)
	if status != fiber.StatusOK {
		t.Fatalf("public term status = %d body %s, want 200", status, raw)
	}
	var publicTerm struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &publicTerm); err != nil {
		t.Fatalf("decode public term: %v", err)
	}
	seo, _ = publicTerm.Data["seo"].(map[string]any)
	if seo["title"] != "Changed title" || seo["description"] != "Changed description" {
		t.Fatalf("public seo = %#v", publicTerm.Data["seo"])
	}

	body["seo"] = map[string]any{"title": 42}
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+id, token, body)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("numeric seo title status = %d body %s, want 422", status, raw)
	}
}

func TestEntryTermsUseEntryEditPermission(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	owner, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Owner", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	other, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Other", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create other author: %v", err)
	}
	otherToken, _, err := authStore.CreateToken(ctx, other.ID, "test", nil)
	if err != nil {
		t.Fatalf("create other token: %v", err)
	}
	entry, err := content.NewStore(pool, &testdb.Notifier{}).Create(ctx, content.Input{
		Type: "post", Slug: termSlug("permission-entry"), Lang: "en", Title: "Permission entry",
	}, &owner)
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", otherToken,
		map[string]any{"term_ids": []string{}})
	if status != fiber.StatusForbidden {
		t.Fatalf("other author replace terms status = %d body %s, want 403", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", otherToken, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("other author read terms status = %d body %s, want 403", status, raw)
	}
}

func TestPublicTermUnknownTaxonomyReturns404(t *testing.T) {
	app, _ := testApp(t)
	public := ""

	for _, path := range []string{
		"/api/public/v1/terms/foo/en/missing",
		"/api/public/v1/terms/foo/en/missing/entries",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, public, nil)
		if status != fiber.StatusNotFound {
			t.Fatalf("%s status = %d body %s, want 404", path, status, raw)
		}
	}
}

func TestTermListRoutesPaginate(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	lang := "l" + suffix
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ($1, $1)`, lang); err != nil {
		t.Fatalf("create pagination language: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM entries WHERE lang = $1`, `DELETE FROM terms WHERE lang = $1`, `DELETE FROM languages WHERE code = $1`} {
			if _, err := pool.Exec(context.Background(), q, lang); err != nil {
				t.Errorf("remove pagination language: %v", err)
			}
		}
	})

	const total = 105
	termBatch := &pgx.Batch{}
	targetTermID := uuid.New()
	targetSlug := "page-term-" + suffix + "-000"
	for i := 0; i < total; i++ {
		id := uuid.New()
		if i == 0 {
			id = targetTermID
		}
		slug := fmt.Sprintf("page-term-%s-%03d", suffix, i)
		termBatch.Queue(`INSERT INTO terms (id, taxonomy, lang, slug, name, description, translation_group)
			VALUES ($1, 'tag', $2, $3, $4, '', $5)`,
			id, lang, slug, fmt.Sprintf("Page term %03d", i), uuid.New())
	}
	termResults := pool.SendBatch(ctx, termBatch)
	for i := 0; i < total; i++ {
		if _, err := termResults.Exec(); err != nil {
			_ = termResults.Close()
			t.Fatalf("insert pagination term %d: %v", i, err)
		}
	}
	if err := termResults.Close(); err != nil {
		t.Fatalf("insert pagination terms: %v", err)
	}

	entryBatch := &pgx.Batch{}
	for i := 0; i < total; i++ {
		entryID := uuid.New()
		entryBatch.Queue(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, 'post', $2, $3, $4, 'published', $5, now())`,
			entryID, fmt.Sprintf("paginated-entry-%s-%03d", suffix, i), lang, uuid.New(), fmt.Sprintf("Paginated entry %03d", i))
		entryBatch.Queue(`INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entryID, targetTermID)
	}
	entryResults := pool.SendBatch(ctx, entryBatch)
	for i := 0; i < total*2; i++ {
		if _, err := entryResults.Exec(); err != nil {
			_ = entryResults.Close()
			t.Fatalf("insert pagination entry batch statement %d: %v", i, err)
		}
	}
	if err := entryResults.Close(); err != nil {
		t.Fatalf("insert pagination entries: %v", err)
	}

	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	public := ""

	assertPublicTermsLen := func(path string, want int) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, public, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s status = %d body %s, want 200", path, status, raw)
		}
		var page struct {
			Data []terms.CountedTerm `json:"data"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if len(page.Data) != want {
			t.Fatalf("%s len = %d, want %d", path, len(page.Data), want)
		}
	}
	publicTerms := "/api/public/v1/terms?taxonomy=tag&lang=" + lang
	assertPublicTermsLen(publicTerms, 50)
	assertPublicTermsLen(publicTerms+"&limit=200", 100)
	if status, _ := apiRequest(t, app, http.MethodGet, publicTerms+"&limit=10&offset=100", public, nil); status != fiber.StatusBadRequest {
		t.Fatalf("public terms offset status = %d, want 400", status)
	}

	assertAdminTermsLen := func(path string, want int) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, editorToken, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s status = %d body %s, want 200", path, status, raw)
		}
		list := decodeData[[]terms.Term](t, raw)
		if len(list) != want {
			t.Fatalf("%s len = %d, want %d", path, len(list), want)
		}
	}
	adminTerms := "/api/v1/admin/terms?taxonomy=tag&lang=" + lang
	assertAdminTermsLen(adminTerms, 50)
	assertAdminTermsLen(adminTerms+"&limit=200", 100)
	assertAdminTermsLen(adminTerms+"&limit=10&offset=100", 5)

	assertEntriesLen := func(path string, want int) {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, public, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s status = %d body %s, want 200", path, status, raw)
		}
		list := decodeData[[]content.Entry](t, raw)
		if len(list) != want {
			t.Fatalf("%s len = %d, want %d", path, len(list), want)
		}
	}
	termEntries := "/api/public/v1/terms/tag/" + lang + "/" + targetSlug + "/entries"
	assertEntriesLen(termEntries, 50)
	assertEntriesLen(termEntries+"?limit=200", 100)
}
