package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestSettingsAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	token := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Settings", role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	admin := token(auth.RoleAdministrator)
	editor := token(auth.RoleEditor)
	name := "Site " + uuid.NewString()[:8]
	body := map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": name}}}

	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", editor, body); status != fiber.StatusForbidden {
		t.Fatalf("editor put = %d %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", editor, nil); status != fiber.StatusForbidden {
		t.Fatalf("editor get = %d %s, want 403", status, raw)
	}

	unknown := map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": name}}, "footer_html": "<script>"}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, unknown)
	if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "footer_html") {
		t.Fatalf("unknown key put = %d %s, want 422 naming the key", status, raw)
	}
	bad := map[string]any{"bing_site_verification": "not-a-token"}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, bad); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("bad value put = %d %s, want 422", status, raw)
	}

	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, body); status != fiber.StatusOK {
		t.Fatalf("admin put = %d %s, want 200", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", admin, nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), name) {
		t.Fatalf("admin get = %d %s, want the saved name", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/settings", "", nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), name) {
		t.Fatalf("public get = %d %s, want the saved name", status, raw)
	}
}

func TestSettingsSiteIconAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	u, err := auth.NewStore(pool).CreateUser(ctx, uuid.NewString()+"@example.test", "Settings", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	admin, _, err := auth.NewStore(pool).CreateToken(ctx, u.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	icon := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status, width, height)
		VALUES ($1, 'icon.png', 'icon.png', 'image/png', 1, '0123456789abcdef', 'live', 512, 512)`, icon); err != nil {
		t.Fatalf("insert icon media: %v", err)
	}

	badIcons := map[string]uuid.UUID{"unknown": uuid.New()}
	for name, vals := range map[string][3]any{"jpeg": {"image/jpeg", 512, 512}, "small": {"image/png", 511, 511}, "wide": {"image/png", 512, 513}, "dimensions": {"image/png", nil, nil}} {
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status, width, height)
			VALUES ($1, $2, 'bad.png', $3, 1, 'x', 'live', $4, $5)`, id, id.String()+".png", vals[0], vals[1], vals[2]); err != nil {
			t.Fatalf("insert %s media: %v", name, err)
		}
		badIcons[name] = id
	}
	for name, wrong := range badIcons {
		status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, map[string]any{"site_icon_id": wrong.String()})
		if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "site_icon_id") {
			t.Fatalf("%s icon put = %d %s, want 422 naming site_icon_id", name, status, raw)
		}
		if name == "jpeg" && !strings.Contains(string(raw), "Site icon must be a PNG; the chosen file is not a PNG") {
			t.Errorf("jpeg icon refusal = %s, want Site icon to explain the file is not a PNG", raw)
		}
		if name == "wide" && !strings.Contains(string(raw), "Site icon must be square; the chosen file is 512 × 513 pixels") {
			t.Errorf("wide icon refusal = %s, want Site icon to explain the 512 × 513 shape", raw)
		}
		if name == "small" && !strings.Contains(string(raw), "Site icon must be at least 512 × 512 pixels; the chosen file is 511 × 511 pixels") {
			t.Errorf("small icon refusal = %s, want Site icon to explain the 511 × 511 size", raw)
		}
		if name == "unknown" && !strings.Contains(string(raw), "Site icon is not in the media library") {
			t.Errorf("unknown icon refusal = %s, want Site icon to explain the missing file", raw)
		}
		if name == "dimensions" && !strings.Contains(string(raw), "Site icon dimensions are missing; choose a square PNG of at least 512 × 512 pixels") {
			t.Errorf("dimensions icon refusal = %s, want Site icon to explain the missing dimensions", raw)
		}
	}

	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, map[string]any{"site_icon_id": icon.String()})
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"site_icon_id":"`+icon.String()+`"`) {
		t.Fatalf("icon put = %d %s, want 200 with the icon id", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/settings", "", nil)
	want := `"site_icon":{"url":"/media/icon.png","width":512,"height":512,"version":"01234567"}`
	if status != fiber.StatusOK || !strings.Contains(string(raw), want) {
		t.Fatalf("public settings = %d %s, want %s", status, raw, want)
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, map[string]any{"site_url": "https://example.org"})
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"site_icon_id":"`+icon.String()+`"`) {
		t.Fatalf("put without site_icon_id = %d %s, want the stored icon kept", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, map[string]any{"site_icon_id": nil})
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"site_icon_id":null`) {
		t.Fatalf("clear icon put = %d %s, want 200 with a null icon id", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/settings", "", nil)
	if status != fiber.StatusOK || strings.Contains(string(raw), "site_icon") {
		t.Fatalf("public settings after clearing = %d %s, want no site icon", status, raw)
	}
}

func TestSettingsHomeEntryErrorNamesLanguage(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	u, err := auth.NewStore(pool).CreateUser(ctx, uuid.NewString()+"@example.test", "Settings", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	admin, _, err := auth.NewStore(pool).CreateToken(ctx, u.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	other := publicAPILanguage(t, pool)
	published := time.Now()
	foreign, _ := insertPublicAPIEntry(t, pool, other, "foreign-home", "published", &published, nil, "", "")
	field := "languages.en.home_entry_id"

	for name, home := range map[string]uuid.UUID{"wrong language": foreign, "missing entry": uuid.New()} {
		body := map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": "Site", "home_entry_id": home.String()}}}
		status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, body)
		if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+field+`"`) {
			t.Errorf("%s as the en home = %d %s, want 422 naming %s", name, status, raw, field)
		}
	}
}

func TestUndecodableAgentSettingsAreReportedAndCanBeReplaced(t *testing.T) {
	app, pool := testApp(t)
	admin, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, agent_settings) VALUES (true, '{"ai_policy":"yes"}')
		ON CONFLICT (id) DO UPDATE SET agent_settings = EXCLUDED.agent_settings`); err != nil {
		t.Fatalf("store undecodable agent_settings: %v", err)
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	read := func(path, token string) map[string]json.RawMessage {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, token, nil)
		var body struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || status != fiber.StatusOK {
			t.Fatalf("%s = %d %s (%v), want 200", path, status, raw, err)
		}
		return body.Data
	}
	for range 2 {
		public := read("/api/public/v1/settings", "")
		if _, ok := public["agent_settings"]; ok || string(public["agent_settings_unreadable"]) != "true" {
			t.Fatalf("public settings = %v, want agent_settings left out and agent_settings_unreadable", public)
		}
		if _, ok := public["languages"]; !ok {
			t.Fatalf("public settings lost languages with agent_settings: %v", public)
		}
	}
	if count := strings.Count(logs.String(), "settings.agent_settings_invalid"); count != 1 {
		t.Fatalf("invalid agent_settings log count = %d, want 1; logs:\n%s", count, logs.String())
	}
	if got := read("/api/v1/admin/settings", admin); string(got["agent_settings_unreadable"]) != "true" {
		t.Fatalf("admin settings = %v, want agent_settings_unreadable", got)
	}

	// A save from another settings screen leaves the value for its owner to look at.
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, map[string]any{"timezone": "UTC"}); status != fiber.StatusOK ||
		!strings.Contains(string(raw), `"agent_settings_unreadable":true`) {
		t.Fatalf("save without agent_settings = %d %s, want 200 and the value still unreadable", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin,
		map[string]any{"agent_settings": map[string]any{"ai_policy": map[string]any{"ai_train": false}}}); status != fiber.StatusOK {
		t.Fatalf("save with agent_settings = %d %s, want 200", status, raw)
	}
	for path, token := range map[string]string{"/api/public/v1/settings": "", "/api/v1/admin/settings": admin} {
		if got := read(path, token); got["agent_settings_unreadable"] != nil || got["agent_settings"] == nil {
			t.Errorf("%s after the save = %v, want readable agent_settings", path, got)
		}
	}
}

func TestSettingsAPIIncludesSEOTemplates(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	admin, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	body := map[string]any{
		"languages": map[string]any{"en": map[string]any{"site_name": "Template Site"}},
		"seo_templates": map[string]any{
			"title":       "%title% · %site%",
			"description": "%description%",
			"category":    map[string]any{"title": "Category: %title% · %site%"},
			"tag":         map[string]any{"description": "Tagged %title%"},
			"post":        map[string]any{"title": "Post: %title%", "noindex": true},
		},
	}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, body)
	if status != fiber.StatusOK {
		t.Fatalf("put seo templates = %d %s, want 200", status, raw)
	}
	body["seo_templates"].(map[string]any)["category"].(map[string]any)["title"] = "%term% | %sitename%"
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, body)
	if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "seo_templates.category.title") || !strings.Contains(string(raw), "%term%") {
		t.Fatalf("unknown seo template variable = %d %s, want 422 naming the field and variable", status, raw)
	}
	body["seo_templates"].(map[string]any)["category"].(map[string]any)["title"] = "Category: %title% · %site%"

	for _, path := range []string{"/api/v1/admin/settings", "/api/public/v1/settings"} {
		token := token
		if strings.HasPrefix(path, "/api/public/") {
			token = "public-token-123456"
		}
		status, raw = apiRequest(t, app, http.MethodGet, path, token, nil)
		if status != fiber.StatusOK || !strings.Contains(string(raw), "Category: %title% · %site%") ||
			!strings.Contains(string(raw), `"post":{"title":"Post: %title%","noindex":true}`) {
			t.Fatalf("%s = %d %s, want saved category template and post defaults", path, status, raw)
		}
	}

	body["site_url"] = "https://example.org/"
	body["maintenance_mode"] = true
	body["robots_txt"] = "User-agent: *\nDisallow: /tmp/\n"
	body["scheduled_publishing"] = false
	if status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, body); status != fiber.StatusOK {
		t.Fatalf("put site behavior settings = %d %s, want 200", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", token, nil)
	for _, want := range []string{`"site_url":"https://example.org"`, `"maintenance_mode":true`, `"robots_txt":"User-agent: *\nDisallow: /tmp/\n"`, `"scheduled_publishing":false`} {
		if status != fiber.StatusOK || !strings.Contains(string(raw), want) {
			t.Fatalf("admin get = %d %s, want %s", status, raw, want)
		}
	}
	body["site_url"] = "https://example.org/blog"
	if status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, body); status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "site_url") {
		t.Fatalf("site_url with a path = %d %s, want 422 naming site_url", status, raw)
	}
	delete(body, "site_url")
	delete(body, "maintenance_mode")
	delete(body, "robots_txt")
	delete(body, "scheduled_publishing")

	body["seo_templates"].(map[string]any)["category"].(map[string]any)["unknown"] = "x"
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, body)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("unknown nested seo template key = %d %s, want 422", status, raw)
	}
}

func TestSettingsAPIRefusesStaleSave(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	admin, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, map[string]any{}); status != fiber.StatusOK {
		t.Fatalf("first put = %d %s, want 200", status, raw)
	}
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", token, nil)
	var read struct {
		Data struct {
			UpdatedAt string `json:"updated_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &read); status != fiber.StatusOK || err != nil || read.Data.UpdatedAt == "" {
		t.Fatalf("get = %d %s (%v), want updated_at", status, raw, err)
	}

	fresh := map[string]any{"maintenance_mode": true, "updated_at": read.Data.UpdatedAt}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, fresh); status != fiber.StatusOK {
		t.Fatalf("put with the read updated_at = %d %s, want 200", status, raw)
	}
	stale := map[string]any{"robots_txt": "User-agent: *\n", "updated_at": read.Data.UpdatedAt}
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", token, stale)
	if status != fiber.StatusConflict || !strings.Contains(string(raw), "reload") {
		t.Fatalf("put with a stale updated_at = %d %s, want 409", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", token, nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"maintenance_mode":true`) {
		t.Fatalf("after stale put = %d %s, want maintenance mode kept on", status, raw)
	}
}

func TestSettingsAPIAgentSettings(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	token := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Agents", role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	admin := token(auth.RoleAdministrator)
	editor := token(auth.RoleEditor)
	body := map[string]any{"agent_settings": map[string]any{"ai_policy": map[string]any{"ai_train": true}}}

	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", editor, body); status != fiber.StatusForbidden {
		t.Fatalf("editor put = %d %s, want 403", status, raw)
	}
	bad := map[string]any{"agent_settings": map[string]any{"ai_crawlers": map[string]any{"NotABot": "block"}}}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, bad)
	if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "agent_settings.ai_crawlers") {
		t.Fatalf("unknown crawler put = %d %s, want 422 naming agent_settings.ai_crawlers", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, body); status != fiber.StatusOK {
		t.Fatalf("admin put = %d %s, want 200", status, raw)
	}

	type policyBody struct {
		Data struct {
			AgentSettings struct {
				AIPolicy map[string]bool `json:"ai_policy"`
			} `json:"agent_settings"`
		} `json:"data"`
	}
	for _, path := range []string{"/api/v1/admin/settings", "/api/public/v1/settings"} {
		tok := admin
		if strings.HasPrefix(path, "/api/public/") {
			tok = ""
		}
		status, raw := apiRequest(t, app, http.MethodGet, path, tok, nil)
		var got policyBody
		if status != fiber.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("get %s = %d %s", path, status, raw)
		}
		if p := got.Data.AgentSettings.AIPolicy; len(p) != 1 || !p["ai_train"] {
			t.Fatalf("get %s ai_policy = %v, want only ai_train true", path, p)
		}
	}
}

func TestSettingsAPIAgentSettingsNullRejected(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Agents", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	admin, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	const path = "/api/v1/admin/settings"

	seed := map[string]any{"agent_settings": map[string]any{
		"ai_policy":   map[string]any{"ai_train": true},
		"ai_crawlers": map[string]any{"GPTBot": "block"},
	}}
	if status, raw := apiRequest(t, app, http.MethodPut, path, admin, seed); status != fiber.StatusOK {
		t.Fatalf("seed put = %d %s, want 200", status, raw)
	}
	stored := func() string {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, admin, nil)
		var got struct {
			Data struct {
				AgentSettings json.RawMessage `json:"agent_settings"`
			} `json:"data"`
		}
		if status != fiber.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("get = %d %s", status, raw)
		}
		return string(got.Data.AgentSettings)
	}
	seeded := stored()
	if !strings.Contains(seeded, `"ai_train":true`) || !strings.Contains(seeded, `"GPTBot":"block"`) {
		t.Fatalf("seeded agent_settings = %s, want ai_train and the GPTBot rule", seeded)
	}

	for body, field := range map[string]string{
		`{"agent_settings":null}`:                 "agent_settings",
		`{"AGENT_SETTINGS":{"ai_policy":null}}`:   "agent_settings.ai_policy",
		`{"agent_settings":{"AI_Policy":null}}`:   "agent_settings.ai_policy",
		`{"agent_settings":{"ai_crawlers":null}}`: "agent_settings.ai_crawlers",
	} {
		status, raw := apiRequest(t, app, http.MethodPut, path, admin, json.RawMessage(body))
		if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), field) {
			t.Errorf("PUT %s = %d %s, want 422 naming %s", body, status, raw, field)
		}
		if strings.Contains(string(raw), "omit it") {
			t.Errorf("PUT %s error %s suggests omitting a nested field", body, raw)
		}
		if got := stored(); got != seeded {
			t.Errorf("after PUT %s agent_settings = %s, want unchanged %s", body, got, seeded)
		}
	}

	if status, raw := apiRequest(t, app, http.MethodPut, path, admin, map[string]any{"maintenance_mode": true}); status != fiber.StatusOK {
		t.Fatalf("put without agent_settings = %d %s, want 200", status, raw)
	}
	if got := stored(); got != seeded {
		t.Fatalf("after a put without agent_settings = %s, want unchanged %s", got, seeded)
	}
}
