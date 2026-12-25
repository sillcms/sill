package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/globals"
	"gocms/api/internal/testdb"
)

func TestGlobalsListIsPaged(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	admin, _, err := authStore.IssueToken(ctx, testdb.User(t, pool, "administrator"), auth.Credential{}, auth.NewToken{Name: "globals"})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	editor, _, err := authStore.IssueToken(ctx, testdb.User(t, pool, "editor"), auth.Credential{}, auth.NewToken{Name: "globals"})
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO globals (key, label, type, public, "values")
		SELECT 'zzpage_' || substr(md5(n::text), 1, 20), 'zz page ' || n, 'text', true, '{}'::jsonb
		FROM generate_series(1, 105) n`); err != nil {
		t.Fatalf("insert globals: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO globals (key, label, type, public, "values")
		VALUES ('zzpage_0hidden', 'zz page hidden', 'text', false, '{}'::jsonb)`); err != nil {
		t.Fatalf("insert hidden global: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM globals WHERE key LIKE 'zzpage\_%'`) })
	var hiddenPosition, publicRows int
	if err := pool.QueryRow(ctx, `WITH ordered AS (
		SELECT key, (row_number() OVER (ORDER BY key))::int AS position FROM globals
	) SELECT position FROM ordered WHERE key = 'zzpage_0hidden'`).Scan(&hiddenPosition); err != nil {
		t.Fatalf("locate hidden fixture: %v", err)
	}
	if hiddenPosition > 100 {
		t.Fatalf("hidden fixture sorts at row %d, want it inside the first 100", hiddenPosition)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM globals WHERE public`).Scan(&publicRows); err != nil {
		t.Fatalf("count public globals: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("default list status = %d body %s, want 200", status, raw)
	}
	if got := len(decodeData[[]globals.Global](t, raw)); got != 50 {
		t.Fatalf("default list length = %d, want 50", got)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?limit=500", admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("clamped list status = %d body %s, want 200", status, raw)
	}
	page := decodeData[[]globals.Global](t, raw)
	if len(page) != 100 {
		t.Fatalf("clamped list length at offset zero = %d, want the maximum 100", len(page))
	}
	adminPage := page

	// The hidden row sorts inside the first 100 rows; filtering it after LIMIT
	// would leave an editor's page short and shift the rows OFFSET counts.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?limit=100", editor, nil)
	if status != fiber.StatusOK {
		t.Fatalf("editor list status = %d body %s, want 200", status, raw)
	}
	page = decodeData[[]globals.Global](t, raw)
	if len(page) != 100 || strings.Contains(string(raw), "zzpage_0hidden") {
		t.Fatalf("editor first page length = %d body %s, want 100 public rows without the hidden one", len(page), raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?limit=100&offset=100", editor, nil)
	if status != fiber.StatusOK {
		t.Fatalf("editor second page status = %d body %s, want 200", status, raw)
	}
	second := decodeData[[]globals.Global](t, raw)
	if want := min(max(publicRows-100, 0), 100); len(second) != want {
		t.Fatalf("editor second page length = %d, want the %d public rows after the first 100", len(second), want)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?limit=1&offset=1", admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("limit 1 offset 1 status = %d body %s, want 200", status, raw)
	}
	if one := decodeData[[]globals.Global](t, raw); len(one) != 1 || one[0].ID != adminPage[1].ID {
		t.Fatalf("limit 1 offset 1 = %s, want only the second global %s", raw, adminPage[1].Key)
	}

	// Paging after a key keeps its place when that global and an earlier one
	// are deleted between two pages; an offset would skip two rows here.
	if _, err := pool.Exec(ctx, `DELETE FROM globals WHERE id = ANY($1)`, []uuid.UUID{adminPage[97].ID, adminPage[98].ID}); err != nil {
		t.Fatalf("delete between pages: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?limit=1&after="+adminPage[98].Key, admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("after a deleted key status = %d body %s, want 200", status, raw)
	}
	if one := decodeData[[]globals.Global](t, raw); len(one) != 1 || one[0].ID != adminPage[99].ID {
		t.Fatalf("after a deleted key = %s, want only the next global %s", raw, adminPage[99].Key)
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals?after=%00", admin, nil); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("after with a NUL byte status = %d body %s, want 422", status, raw)
	}
}

func TestGlobalsAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	token := func(role string, scopes ...string) string {
		t.Helper()
		plaintext, _, err := authStore.IssueToken(ctx, testdb.User(t, pool, role), auth.Credential{}, auth.NewToken{Name: "globals", Scopes: scopes})
		if err != nil {
			t.Fatalf("create %s token: %v", role, err)
		}
		return plaintext
	}
	admin := token("administrator")
	editor := token("editor")
	author := token("author")
	mediaOnly := token("administrator", string(auth.CapMediaUpload))

	key := "phone_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	body := map[string]any{"key": key, "label": "Phone", "type": "text", "values": map[string]any{"en": "555 0100"}}
	for name, tok := range map[string]string{"editor": editor, "author": author, "media-only token": mediaOnly} {
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", tok, body); status != fiber.StatusForbidden {
			t.Fatalf("%s create status = %d body %s, want 403", name, status, raw)
		}
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin, body)
	if status != fiber.StatusCreated {
		t.Fatalf("admin create status = %d body %s, want 201", status, raw)
	}
	created := decodeData[globals.Global](t, raw)
	path := "/api/v1/admin/globals/" + created.ID.String()
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin, body); status != fiber.StatusConflict {
		t.Fatalf("duplicate key status = %d body %s, want 409", status, raw)
	}

	// Editors and authors read the list to pick a value in a block.
	for name, tok := range map[string]string{"editor": editor, "author": author, "admin": admin} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", tok, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s list status = %d body %s, want 200", name, status, raw)
		}
		found := false
		for _, g := range decodeData[[]globals.Global](t, raw) {
			found = found || (g.Key == key && string(g.Values["en"]) == `"555 0100"`)
		}
		if !found {
			t.Fatalf("%s list misses %s: %s", name, key, raw)
		}
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", mediaOnly, nil); status != fiber.StatusForbidden {
		t.Fatalf("token without the capability status = %d body %s, want 403", status, raw)
	}

	// A hidden global reaches only settings:manage, also through a scoped
	// administrator token that may edit entries but not settings.
	hiddenKey := "secret_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin,
		map[string]any{"key": hiddenKey, "label": "Secret", "type": "text", "public": false, "values": map[string]any{"en": "hidden-value"}})
	if status != fiber.StatusCreated {
		t.Fatalf("create hidden status = %d body %s, want 201", status, raw)
	}
	hiddenPath := "/api/v1/admin/globals/" + decodeData[globals.Global](t, raw).ID.String()
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM globals WHERE key = $1`, hiddenKey) })
	scopedEditor := token("administrator", string(auth.CapEntriesEditAny))
	for name, tok := range map[string]string{"editor": editor, "author": author, "scoped token": scopedEditor} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", tok, nil)
		if status != fiber.StatusOK || strings.Contains(string(raw), "hidden-value") || strings.Contains(string(raw), hiddenKey) {
			t.Fatalf("%s list status = %d body %s, want 200 without the hidden global", name, status, raw)
		}
		if status, raw := apiRequest(t, app, http.MethodGet, hiddenPath, tok, nil); status != fiber.StatusNotFound {
			t.Fatalf("%s hidden detail status = %d body %s, want 404", name, status, raw)
		}
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", admin, nil); status != fiber.StatusOK || !strings.Contains(string(raw), hiddenKey) {
		t.Fatalf("admin list status = %d body %s, want the hidden global", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodGet, hiddenPath, admin, nil); status != fiber.StatusOK {
		t.Fatalf("admin hidden detail status = %d body %s, want 200", status, raw)
	}

	update := map[string]any{"label": "Phone", "type": "text", "values": map[string]any{"en": "555 0199"}}
	for _, tok := range []string{editor, author, mediaOnly} {
		if status, raw = apiRequest(t, app, http.MethodPut, path, tok, update); status != fiber.StatusForbidden {
			t.Fatalf("update without settings:manage status = %d body %s, want 403", status, raw)
		}
		if status, raw = apiRequest(t, app, http.MethodDelete, path, tok, nil); status != fiber.StatusForbidden {
			t.Fatalf("delete without settings:manage status = %d body %s, want 403", status, raw)
		}
		if status, raw = apiRequest(t, app, http.MethodGet, path+"/usage", tok, nil); status != fiber.StatusForbidden {
			t.Fatalf("usage without settings:manage status = %d body %s, want 403", status, raw)
		}
	}
	if status, raw = apiRequest(t, app, http.MethodPut, path, admin, update); status != fiber.StatusOK {
		t.Fatalf("admin update status = %d body %s, want 200", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/globals/en", "", nil); status != fiber.StatusOK {
		t.Fatalf("public status = %d body %s", status, raw)
	}
	if got := decodeData[map[string]json.RawMessage](t, raw)[key]; string(got) != `"555 0199"` {
		t.Fatalf("public value = %s, want the updated phone", got)
	}
	if status, _ = apiRequest(t, app, http.MethodGet, "/api/public/v1/globals/zz", "", nil); status != fiber.StatusNotFound {
		t.Fatalf("unknown language status = %d, want 404", status)
	}

	entryID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		VALUES ($1, 'page', $2, 'en', $3, 'published', 'Contact', $4)`, entryID, "contact-"+key[6:], uuid.New(),
		`[{"_type":"block","markDefs":[],"children":[{"_type":"span","text":"Call ","marks":[]},{"_type":"global","_key":"g","key":"`+key+`"}]}]`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM entries WHERE id = $1`, entryID) })
	// The body stores the reference only, so neither the public entry nor
	// search carries the value, whatever later happens to the global.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/page/en/contact-"+key[6:], "", nil)
	if status != fiber.StatusOK || strings.Contains(string(raw), "555 0199") || !strings.Contains(string(raw), `"_type":"global"`) {
		t.Fatalf("public entry status = %d body %s, want the reference without the value", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/search?q=0199&lang=en", "", nil); status != fiber.StatusOK || strings.Contains(string(raw), entryID.String()) {
		t.Fatalf("search status = %d body %s, want no match on the global's value", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, path+"/usage", admin, nil)
	if uses := decodeData[[]globals.Use](t, raw); status != fiber.StatusOK || len(uses) != 1 || uses[0].ID != entryID {
		t.Fatalf("usage status = %d body %s, want the contact page", status, raw)
	}

	if status, raw = apiRequest(t, app, http.MethodDelete, path, admin, nil); status != fiber.StatusNoContent {
		t.Fatalf("delete status = %d body %s, want 204", status, raw)
	}
	if status, _ = apiRequest(t, app, http.MethodGet, path, admin, nil); status != fiber.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", status)
	}
}

func TestGlobalValueErrorNamesItsLanguage(t *testing.T) {
	app, pool := testApp(t)
	admin, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{}, auth.NewToken{Name: "globals"})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin, map[string]any{"key": "booking_long", "label": "Booking", "type": "link",
		"values": map[string]any{"en": map[string]any{"label": "Book", "href": "/" + strings.Repeat("a", 2048)}}})
	var problem struct {
		Errors []struct{ Field, Message string }
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if status != fiber.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != "values.en" ||
		!strings.Contains(problem.Errors[0].Message, "at most 2048 characters") {
		t.Fatalf("status = %d errors = %+v, want 422 on values.en with the limit", status, problem.Errors)
	}
}
