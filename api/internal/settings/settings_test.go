package settings

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

const (
	googleToken = "abcDEF0123456789_-abcDEF0123456789_-abcDE"
	bingToken   = "0123456789ABCDEF0123456789ABCDEF"
)

func TestDecodeInputRejectsUnknownKeys(t *testing.T) {
	for _, body := range []string{
		`{"site_name": "Top level is per language"}`,
		`{"languages": {"en": {"site_name": "x", "logo": "/x.png"}}}`,
		`{"google_site_verification": "", "logo": "/x.png"}`,
	} {
		_, err := DecodeInput(strings.NewReader(body))
		var v ValidationError
		if !errors.As(err, &v) || !strings.HasPrefix(v.Msg, "unknown setting") {
			t.Errorf("DecodeInput(%s) = %v, want unknown setting error", body, err)
		}
	}
	in, err := DecodeInput(strings.NewReader(`{"bing_site_verification": "` + bingToken + `", "languages": {"en": {"site_name": "Site", "tagline": "t", "home_entry_id": null}}}`))
	if err != nil {
		t.Fatalf("valid body rejected: %v", err)
	}
	if in.BingSiteVerification != bingToken || in.Languages["en"].SiteName != "Site" {
		t.Fatalf("decoded %+v", in)
	}
}

func TestNormalizeRejectsUnknownSEOVariable(t *testing.T) {
	in := Input{SEOTemplates: SEOTemplates{Category: SEOTypeTemplates{Title: "%term% | %sitename%"}}}
	err := in.normalize()
	var v ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("normalize() = %v, want ValidationError", err)
	}
	if v.Field != "seo_templates.category.title" || !strings.Contains(v.Msg, "%term%") {
		t.Fatalf("normalize() error = %q field %q, want the field and %%term%% named", v.Msg, v.Field)
	}

	valid := Input{SEOTemplates: SEOTemplates{
		Title:       "%title% | %site% | 100% | %TERM%",
		Description: "%description% and %title%",
		Category:    SEOTypeTemplates{Title: "%title%", Description: "%description%"},
		Tag:         SEOTypeTemplates{Title: "%site%", Description: "100% useful"},
	}}
	if err := valid.normalize(); err != nil {
		t.Fatalf("normalize() with documented variables and other percent text = %v, want ok", err)
	}
}

func TestNormalizeRejectsBadValues(t *testing.T) {
	lang := func(ls LanguageSettings) map[string]LanguageSettings { return map[string]LanguageSettings{"en": ls} }
	tests := []struct {
		name string
		in   Input
		ok   bool
	}{
		{"empty", Input{}, true},
		{"valid", Input{GoogleSiteVerification: googleToken, BingSiteVerification: bingToken, Languages: lang(LanguageSettings{SiteName: "Site", Tagline: "Tag"})}, true},
		{"pasted google meta tag", Input{GoogleSiteVerification: `<meta name="google-site-verification" content="` + googleToken + `">`}, false},
		{"short google token", Input{GoogleSiteVerification: "abc"}, false},
		{"bing token wrong length", Input{BingSiteVerification: bingToken + "0"}, false},
		{"bing token not hex", Input{BingSiteVerification: strings.Repeat("Z", 32)}, false},
		{"200 character name", Input{Languages: lang(LanguageSettings{SiteName: strings.Repeat("ש", MaxSiteName)})}, true},
		{"long name", Input{Languages: lang(LanguageSettings{SiteName: strings.Repeat("n", MaxSiteName+1)})}, false},
		{"long tagline", Input{Languages: lang(LanguageSettings{Tagline: strings.Repeat("t", MaxTagline+1)})}, false},
		{"control character", Input{Languages: lang(LanguageSettings{SiteName: "Site\x00"})}, false},
		{"bad language key", Input{Languages: map[string]LanguageSettings{"EN; DROP": {}}}, false},
		{"iana timezone", Input{Timezone: "Asia/Jerusalem"}, true},
		{"unknown timezone", Input{Timezone: "Mars/Olympus_Mons"}, false},
		{"server local timezone", Input{Timezone: "Local"}, false},
		{"timezone path", Input{Timezone: "../../etc/passwd"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.in.normalize()
			if tt.ok && err != nil {
				t.Fatalf("normalize() = %v, want ok", err)
			}
			var v ValidationError
			if !tt.ok && !errors.As(err, &v) {
				t.Fatalf("normalize() = %v, want ValidationError", err)
			}
		})
	}
}

func insertEntry(t *testing.T, pool *pgxpool.Pool, slug, lang, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'page', $2, $3, $4, $5, 'Settings fixture', CASE WHEN $5 = 'published' THEN now() ELSE NULL END)`,
		id, slug, lang, uuid.New(), status); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

func addGerman(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
}

func TestPutCommentsSettingsPurgesSite(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	enabled := true
	_, err := store.Put(t.Context(), uuid.Nil, Input{Comments: &CommentsInput{Enabled: &enabled, Types: []string{"post"}, BlockedWords: []string{"scam"}}})
	if err != nil {
		t.Fatalf("put comments settings: %v", err)
	}
	if len(notify.Calls()) != 1 || !reflect.DeepEqual(notify.Calls()[0], []string{"site"}) {
		t.Fatalf("comments settings notified %v, want one site purge", notify.Calls())
	}
}

func TestPutStoresAndPurgesSite(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	home := insertEntry(t, pool, "start", "en", "published")

	got, err := store.Put(ctx, uuid.Nil, Input{
		GoogleSiteVerification: googleToken,
		Languages:              map[string]LanguageSettings{"en": {SiteName: "  My Site ", Tagline: "Notes", HomeEntryID: &home}},
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if len(notify.Calls()) != 1 || len(notify.Calls()[0]) != 1 || notify.Calls()[0][0] != "site" {
		t.Fatalf("notified tags = %v, want one site purge", notify.Calls())
	}
	en := got.Languages["en"]
	if got.DefaultLanguage != "en" || got.GoogleSiteVerification != googleToken || en.SiteName != "My Site" || *en.HomeEntryID != home {
		t.Fatalf("put returned %+v", got)
	}

	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if h := pub.Languages["en"].Home; h == nil || h.Type != "page" || h.Slug != "start" {
		t.Fatalf("public home = %+v, want page start", h)
	}

	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'draft' WHERE id = $1`, home); err != nil {
		t.Fatal(err)
	}
	pub, err = store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if pub.Languages["en"].Home != nil {
		t.Fatalf("draft home entry exposed publicly: %+v", pub.Languages["en"].Home)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	cleared, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if cleared.GoogleSiteVerification != "" || len(cleared.Languages) != 0 {
		t.Fatalf("settings after replace with empty input = %+v", cleared)
	}
}

func TestSetupReportsWhetherTheDefaultLanguageHasAHomepage(t *testing.T) {
	pool := testdb.Open(t)
	addGerman(t, pool)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	homepage := func() bool {
		t.Helper()
		got, err := store.Setup(ctx, nil)
		if err != nil {
			t.Fatalf("get settings: %v", err)
		}
		return got.HasHomepage
	}
	if homepage() {
		t.Fatal("a new site reports a homepage")
	}

	german := insertEntry(t, pool, "home", "de", "published")
	if homepage() {
		t.Fatal("a German home page counts for the default language")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('de', $1)`, german); err != nil {
		t.Fatalf("choose the German homepage: %v", err)
	}
	if homepage() {
		t.Fatal("a chosen German homepage counts for the default language")
	}

	automatic := insertEntry(t, pool, "home", "en", "published")
	if !homepage() {
		t.Fatal("the published English page with slug home is not reported")
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'draft' WHERE id = $1`, automatic); err != nil {
		t.Fatal(err)
	}
	if homepage() {
		t.Fatal("a draft page with slug home is reported as a homepage")
	}

	chosen := insertEntry(t, pool, "start", "en", "draft")
	if _, err := pool.Exec(ctx, `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)
		ON CONFLICT (lang) DO UPDATE SET home_entry_id = $1`, chosen); err != nil {
		t.Fatalf("choose an English homepage: %v", err)
	}
	if homepage() {
		t.Fatal("an unpublished chosen homepage is reported")
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`, chosen); err != nil {
		t.Fatal(err)
	}
	if !homepage() {
		t.Fatal("the published chosen homepage is not reported")
	}
}

func TestHomeOfATypeWithoutPagesIsNotPublic(t *testing.T) {
	pool := testdb.Open(t)
	home := insertEntry(t, pool, "welcome", "en", "published")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET type = 'event' WHERE id = $1`, home); err != nil {
		t.Fatal(err)
	}
	event := func(pattern string) model.Type {
		return model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar", URLPattern: pattern, ListColumns: []string{"title"}}
	}
	post := event("/blog/{slug}")
	post.Key = "post"
	store := NewStore(pool, &testdb.Notifier{})
	for _, tt := range []struct {
		name  string
		types []model.Type
		want  *HomeRef
	}{
		{"with pages", []model.Type{post, event("/events/{slug}")}, &HomeRef{Type: "event", Slug: "welcome"}},
		{"without pages", []model.Type{post, event("")}, nil},
		{"no longer declared", []model.Type{post}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, err := model.New(tt.types...)
			if err != nil {
				t.Fatal(err)
			}
			// A save must still work: it sends every setting, the home page too.
			if _, err := store.WithModel(m).Put(t.Context(), uuid.Nil, Input{Languages: map[string]LanguageSettings{"en": {SiteName: "Site", HomeEntryID: &home}}}); err != nil {
				t.Fatalf("put: %v", err)
			}
			pub, err := store.Public(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := pub.Languages["en"]; got.SiteName != "Site" || !reflect.DeepEqual(got.Home, tt.want) {
				t.Errorf("public settings = %+v with home %+v, want home %+v", got, got.Home, tt.want)
			}
		})
	}
}

func TestHomeEntryMustBeInSameLanguage(t *testing.T) {
	pool := testdb.Open(t)
	addGerman(t, pool)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	german := insertEntry(t, pool, "startseite", "de", "published")

	_, err := store.Put(ctx, uuid.Nil, Input{Languages: map[string]LanguageSettings{"en": {SiteName: "Site", HomeEntryID: &german}}})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "languages.en.home_entry_id" {
		t.Fatalf("put with a German home for English = %v, want languages.en.home_entry_id validation error", err)
	}

	missing := uuid.New()
	_, err = store.Put(ctx, uuid.Nil, Input{Languages: map[string]LanguageSettings{"en": {SiteName: "Site", HomeEntryID: &missing}}})
	if !errors.As(err, &v) || v.Field != "languages.en.home_entry_id" {
		t.Fatalf("put with a missing home for English = %v, want languages.en.home_entry_id validation error", err)
	}

	_, err = pool.Exec(ctx, `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)`, german)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("direct insert of a German home for English = %v, want foreign key violation", err)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{Languages: map[string]LanguageSettings{"de": {SiteName: "Seite", HomeEntryID: &german}}}); err != nil {
		t.Fatalf("put with a German home for German: %v", err)
	}
	if _, err := store.Put(ctx, uuid.Nil, Input{Languages: map[string]LanguageSettings{"zz": {SiteName: "Site"}}}); !errors.As(err, &v) || v.Field != "languages" {
		t.Fatalf("put for an unknown language = %v, want languages validation error", err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM entries WHERE id = $1`, german); err != nil {
		t.Fatalf("delete home entry: %v", err)
	}
	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if de := got.Languages["de"]; de.HomeEntryID != nil || de.SiteName != "Seite" {
		t.Fatalf("after deleting the home entry de = %+v, want name kept and home cleared", de)
	}
}

func TestCacheReloadsOnPurge(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cache, err := NewCache(ctx, store)
	if err != nil {
		t.Fatalf("new cache: %v", err)
	}
	channel := "settings_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	listener := &sitecache.NotifyListener{Pool: pool, Store: sitecache.NewMemoryStore(1 << 20), Channel: channel, Settings: cache}
	go func() { _ = listener.Run(ctx) }()

	if _, err := store.Put(ctx, uuid.Nil, Input{Languages: map[string]LanguageSettings{"en": {SiteName: "Renamed"}}}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if p, _ := cache.Public(ctx); p.Languages["en"].SiteName != "" {
		t.Fatalf("cache changed before any purge: %+v", p)
	}
	for ctx.Err() == nil {
		if err := sitecache.NotifyPurge(ctx, pool, channel, []string{"site"}); err != nil {
			t.Fatalf("notify: %v", err)
		}
		if p, _ := cache.Public(ctx); p.Languages["en"].SiteName == "Renamed" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("settings cache did not reload after a purge")
}

type switchableSource struct {
	mu sync.Mutex
	p  Public
}

func (s *switchableSource) Public(context.Context) (Public, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.p, nil
}

func (s *switchableSource) set(p Public) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.p = p
}

func TestCacheSafetyNetReloadWithoutPurge(t *testing.T) {
	source := &switchableSource{p: Public{MaintenanceMode: true}}
	cache, err := NewCache(t.Context(), source)
	if err != nil {
		t.Fatalf("new cache: %v", err)
	}
	cache.ReloadInterval = 5 * time.Millisecond
	source.set(Public{RobotsTxt: "User-agent: *\n"})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go cache.Run(ctx, nil)
	for ctx.Err() == nil {
		if p, _ := cache.Public(ctx); !p.MaintenanceMode && p.RobotsTxt != "" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("cache kept maintenance mode on without a purge notification")
}

func TestDecodeInputRejectsTrailingData(t *testing.T) {
	for _, body := range []string{`{}}`, `{} {}`, `{}]`, `{} x`} {
		if _, err := DecodeInput(strings.NewReader(body)); err == nil {
			t.Errorf("DecodeInput(%s) accepted trailing data", body)
		}
	}
	if _, err := DecodeInput(strings.NewReader("{}\n")); err != nil {
		t.Errorf("DecodeInput with a trailing newline = %v, want ok", err)
	}
}

func TestTimezoneDefaultsToUTCAndIsStored(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Timezone != "UTC" {
		t.Fatalf("timezone with no settings row = %q, want UTC", got.Timezone)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{Timezone: " Asia/Jerusalem "}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || got.Timezone != "Asia/Jerusalem" {
		t.Fatalf("timezone after put = %q, %v; want Asia/Jerusalem", got.Timezone, err)
	}

	_, err = store.Put(ctx, uuid.Nil, Input{Timezone: "Europe/Atlantis"})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "timezone" {
		t.Fatalf("put unknown timezone = %v, want timezone ValidationError", err)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("put empty: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || got.Timezone != "UTC" {
		t.Fatalf("timezone after put without one = %q, %v; want UTC", got.Timezone, err)
	}
}

func insertMedia(t *testing.T, pool *pgxpool.Pool, mime, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
		VALUES ($1, $2, 'share', $3, 1, 'x', $4)`, id, id.String()+".png", mime, status); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	return id
}

func TestSEODefaultsRoundTrip(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	image := insertMedia(t, pool, "image/png", "live")
	templates := SEOTemplates{
		Category: SEOTypeTemplates{Noindex: true},
		Tag:      SEOTypeTemplates{Title: "%title%", Noindex: true},
		Post:     SEOTypeTemplates{Title: "%title% | %site%", Description: "%description%", Noindex: true},
		Page:     SEOTypeTemplates{Title: "%title% · %site%", Noindex: true},
	}
	got, err := store.Put(ctx, uuid.Nil, Input{
		SEOTemplates:        templates,
		DefaultShareImageID: &image,
		Languages:           map[string]LanguageSettings{"en": {SiteName: "Site", Description: "  Notes on things  "}},
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if got.SEOTemplates != templates || got.DefaultShareImageID == nil || *got.DefaultShareImageID != image || got.Languages["en"].Description != "Notes on things" {
		t.Fatalf("put returned %+v", got)
	}

	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if pub.SEOTemplates != templates || pub.DefaultShareImage != "/media/"+image.String()+".png" || pub.Languages["en"].Description != "Notes on things" {
		t.Fatalf("public = %+v", pub)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM media WHERE id = $1`, image); err != nil {
		t.Fatalf("delete media: %v", err)
	}
	if pub, err = store.Public(ctx); err != nil || pub.DefaultShareImage != "" {
		t.Fatalf("public after deleting the share image = %+v, %v; want no image", pub, err)
	}
	if got, err = store.Get(ctx); err != nil || got.DefaultShareImageID != nil {
		t.Fatalf("settings after deleting the share image = %+v, %v; want the reference cleared", got, err)
	}
}

func TestShareImageMustBeLiveImage(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	for name, id := range map[string]uuid.UUID{
		"pdf":     insertMedia(t, pool, "application/pdf", "live"),
		"pending": insertMedia(t, pool, "image/png", "pending"),
		"unknown": uuid.New(),
	} {
		_, err := store.Put(ctx, uuid.Nil, Input{DefaultShareImageID: &id})
		var v ValidationError
		if !errors.As(err, &v) || v.Field != "default_share_image_id" {
			t.Errorf("%s share image: put = %v, want default_share_image_id validation error", name, err)
		}
	}
}

func TestNormalizeSiteURLAndRobotsTxt(t *testing.T) {
	tests := []struct {
		name    string
		siteURL string
		robots  string
		want    string
		ok      bool
	}{
		{"empty", "", "", "", true},
		{"origin", " https://example.com/ ", "", "https://example.com", true},
		{"origin with port", "http://localhost:8080", "", "http://localhost:8080", true},
		{"highest port", "https://example.com:65535", "", "https://example.com:65535", true},
		{"port out of range", "https://example.com:65536", "", "", false},
		{"port zero", "https://example.com:0", "", "", false},
		{"empty port", "https://example.com:", "", "", false},
		{"no scheme", "example.com", "", "", false},
		{"other scheme", "ftp://example.com", "", "", false},
		{"path", "https://example.com/blog", "", "", false},
		{"query", "https://example.com/?a=1", "", "", false},
		{"fragment", "https://example.com/#top", "", "", false},
		{"userinfo", "https://user:pw@example.com", "", "", false},
		{"long url", "https://" + strings.Repeat("a", MaxSiteURL) + ".com", "", "", false},
		{"robots with line breaks", "", "User-agent: *\r\nDisallow:\t/tmp/\n", "", true},
		{"robots control character", "", "User-agent: *\x00", "", false},
		{"robots too long", "", strings.Repeat("#", MaxRobotsTxt+1), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Input{SiteURL: tt.siteURL, RobotsTxt: tt.robots}
			err := in.normalize()
			if tt.ok {
				if err != nil || in.SiteURL != tt.want {
					t.Fatalf("normalize() = %v, site_url %q; want ok, %q", err, in.SiteURL, tt.want)
				}
				return
			}
			var v ValidationError
			if !errors.As(err, &v) || (v.Field != "site_url" && v.Field != "robots_txt") {
				t.Fatalf("normalize() = %v, want a site_url or robots_txt ValidationError", err)
			}
		})
	}
}

func TestSiteBehaviorSettingsRoundTripAndPurge(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()

	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.ScheduledPublishing || got.MaintenanceMode || got.SiteURL != "" || got.RobotsTxt != "" {
		t.Fatalf("defaults with no settings row = %+v, want scheduling on and the rest empty", got)
	}

	off := false
	robots := "User-agent: *\nDisallow: /drafts/\n"
	got, err = store.Put(ctx, uuid.Nil, Input{SiteURL: "https://example.com/", MaintenanceMode: true, RobotsTxt: robots, ScheduledPublishing: &off})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if got.SiteURL != "https://example.com" || !got.MaintenanceMode || got.RobotsTxt != robots || got.ScheduledPublishing {
		t.Fatalf("put returned %+v", got)
	}
	if calls := notify.Calls(); len(calls) != 1 || len(calls[0]) != 1 || calls[0][0] != "site" {
		t.Fatalf("notified tags = %v, want one site purge", calls)
	}
	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if pub.SiteURL != "https://example.com" || !pub.MaintenanceMode || pub.RobotsTxt != robots {
		t.Fatalf("public = %+v, want the address, maintenance mode and robots.txt", pub)
	}

	got, err = store.Put(ctx, uuid.Nil, Input{SiteURL: "https://moved.example", MaintenanceMode: true, RobotsTxt: robots, ScheduledPublishing: &off})
	if err != nil || got.SiteURL != "https://moved.example" {
		t.Fatalf("put new address = %+v, %v", got, err)
	}
	if calls := notify.Calls(); len(calls) != 2 || calls[1][0] != "site" {
		t.Fatalf("notified tags after an address-only change = %v, want a second site purge", calls)
	}
	if _, err := store.Put(ctx, uuid.Nil, Input{SiteURL: "https://moved.example", RobotsTxt: robots, ScheduledPublishing: &off}); err != nil {
		t.Fatalf("put maintenance off: %v", err)
	}
	if calls := notify.Calls(); len(calls) != 3 || calls[2][0] != "site" {
		t.Fatalf("notified tags after turning maintenance off = %v, want a third site purge", calls)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("put empty: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || !got.ScheduledPublishing || got.MaintenanceMode || got.SiteURL != "" {
		t.Fatalf("after put without the fields = %+v, %v; want defaults", got, err)
	}
}

func TestPutAfterReadingUnsavedSettings(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	ctx := t.Context()
	var never time.Time
	if _, err := store.Put(ctx, uuid.Nil, Input{MaintenanceMode: true, UpdatedAt: &never}); err != nil {
		t.Fatalf("first save = %v, want it to pass", err)
	}
	if _, err := store.Put(ctx, uuid.Nil, Input{RobotsTxt: "User-agent: *\n", UpdatedAt: &never}); !errors.Is(err, ErrStale) {
		t.Fatalf("second save from the same read = %v, want ErrStale", err)
	}
	if got, err := store.Get(ctx); err != nil || !got.MaintenanceMode {
		t.Errorf("maintenance mode = %v, %v; want the first save kept", got.MaintenanceMode, err)
	}
}

func TestPutRefusesStaleRead(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("first put: %v", err)
	}
	read, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, err := store.Put(ctx, uuid.Nil, Input{MaintenanceMode: true, UpdatedAt: read.UpdatedAt}); err != nil {
		t.Fatalf("put with a current read: %v", err)
	}
	calls := len(notify.Calls())
	_, err = store.Put(ctx, uuid.Nil, Input{RobotsTxt: "User-agent: *\n", UpdatedAt: read.UpdatedAt})
	if !errors.Is(err, ErrStale) || !errors.Is(err, db.ErrConflict) {
		t.Fatalf("put with a stale read = %v, want ErrStale", err)
	}
	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get after stale put: %v", err)
	}
	if !got.MaintenanceMode || got.RobotsTxt != "" {
		t.Fatalf("after stale put = %+v, want the newer save kept", got)
	}
	if len(notify.Calls()) != calls {
		t.Fatalf("stale put notified %v", notify.Calls()[calls:])
	}
	if _, err := store.Put(ctx, uuid.Nil, Input{MaintenanceMode: false}); err != nil {
		t.Fatalf("put without updated_at: %v", err)
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func mode(m string) *string { return &m }

func TestRenderModeSetting(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	store.DefaultRenderMode = RenderStatic
	ctx := t.Context()
	logs := captureLogs(t)
	admin := uuid.New()

	got, err := store.Get(ctx)
	if err != nil || got.RenderMode != nil || got.EffectiveRenderMode != RenderLive {
		t.Fatalf("default static without the static publisher = %v %q, %v; want inherited live", got.RenderMode, got.EffectiveRenderMode, err)
	}
	_, err = store.Put(ctx, admin, Input{RenderMode: mode(RenderStatic)})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "render_mode" {
		t.Fatalf("put static without the static publisher = %v, want a render_mode ValidationError", err)
	}
	if _, err := store.Put(ctx, admin, Input{RenderMode: mode("hybrid")}); !errors.As(err, &v) || v.Field != "render_mode" {
		t.Fatalf("put hybrid = %v, want a render_mode ValidationError", err)
	}

	store.StaticBuilds = true
	if got, err = store.Get(ctx); err != nil || got.RenderMode != nil || got.EffectiveRenderMode != RenderStatic {
		t.Fatalf("unsaved mode = %v %q, %v; want inherited static", got.RenderMode, got.EffectiveRenderMode, err)
	}
	// A save that leaves render_mode out keeps inheriting the server default.
	if got, err = store.Put(ctx, admin, Input{MaintenanceMode: true}); err != nil || got.RenderMode != nil || got.EffectiveRenderMode != RenderStatic {
		t.Fatalf("put without render_mode = %v %q, %v; want inherited static", got.RenderMode, got.EffectiveRenderMode, err)
	}
	if strings.Contains(logs.String(), "settings.render_mode_changed") {
		t.Fatalf("logged a render mode change without one:\n%s", logs)
	}

	if got, err = store.Put(ctx, admin, Input{RenderMode: mode(RenderLive)}); err != nil || got.RenderMode == nil || *got.RenderMode != RenderLive || got.EffectiveRenderMode != RenderLive {
		t.Fatalf("put live = %v %q, %v; want saved live", got.RenderMode, got.EffectiveRenderMode, err)
	}
	if line := logs.String(); !strings.Contains(line, "from=static to=live actor_id="+admin.String()) {
		t.Fatalf("render mode log = %q, want static to live by the administrator", line)
	}
	pub, err := store.Public(ctx)
	if err != nil || pub.RenderMode != RenderLive {
		t.Fatalf("public render mode = %q, %v; want the saved live over the static default", pub.RenderMode, err)
	}

	before := len(notify.Calls())
	if got, err = store.Put(ctx, admin, Input{}); err != nil || got.RenderMode != nil || got.EffectiveRenderMode != RenderStatic {
		t.Fatalf("put null after live = %v %q, %v; want inherited static again", got.RenderMode, got.EffectiveRenderMode, err)
	}
	if calls := notify.Calls(); len(calls) != before+1 || calls[before][0] != "site" {
		t.Fatalf("notified tags = %v, want a site republish that runs the static build", calls)
	}
	if m, err := store.RenderMode(ctx); err != nil || m != RenderStatic {
		t.Fatalf("RenderMode = %q, %v; want static", m, err)
	}

	store.StaticBuilds = false
	if got, err = store.Get(ctx); err != nil || got.EffectiveRenderMode != RenderLive {
		t.Fatalf("static after the static publisher is removed = %q, %v; want live", got.EffectiveRenderMode, err)
	}
}

func TestRenderModeLogUsesModeReadUnderLock(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	store.StaticBuilds = true
	ctx := t.Context()
	if _, err := store.Put(ctx, uuid.Nil, Input{RenderMode: mode(RenderLive)}); err != nil {
		t.Fatalf("put live: %v", err)
	}
	logs := captureLogs(t)

	// Another save holds the row and switches to static while this one waits.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE site_settings SET render_mode = 'static'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := store.Put(ctx, uuid.Nil, Input{RenderMode: mode(RenderLive)})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the concurrent save never waited for the row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("put live: %v", err)
	}
	if line := logs.String(); !strings.Contains(line, "from=static to=live") {
		t.Fatalf("render mode log = %q, want the static to live change after the other save", line)
	}
}

func TestSettingsReportAIPolicyDefault(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	store.AIPolicyDefault = AIPolicyDefault{Search: false, AIInput: true, AITrain: true}
	ctx := t.Context()

	got, err := store.Get(ctx)
	if err != nil || got.AIPolicyDefault != store.AIPolicyDefault {
		t.Fatalf("get ai_policy_default = %+v, %v; want %+v", got.AIPolicyDefault, err, store.AIPolicyDefault)
	}
	got, err = store.Put(ctx, uuid.New(), Input{AgentSettings: &AgentSettings{AIPolicy: AIPolicy{AITrain: new(false)}}})
	if err != nil || got.AIPolicyDefault != store.AIPolicyDefault {
		t.Fatalf("put ai_policy_default = %+v, %v; want %+v", got.AIPolicyDefault, err, store.AIPolicyDefault)
	}
	if got.AgentSettings.AIPolicy.AITrain == nil || *got.AgentSettings.AIPolicy.AITrain {
		t.Fatalf("stored ai_train = %v, want false over the default", got.AgentSettings.AIPolicy.AITrain)
	}
}

func TestWritingBrief(t *testing.T) {
	pool := testdb.Open(t)
	s := NewStore(pool, &testdb.Notifier{})
	save := func(brief *string) (Settings, error) {
		return s.Put(t.Context(), uuid.Nil, Input{WritingBrief: brief})
	}
	saved, err := save(new("  Say we.\n\tNo jargon.\n"))
	if err != nil || saved.WritingBrief != "Say we.\n\tNo jargon." {
		t.Fatalf("save = %q, %v, want the trimmed text with its line breaks", saved.WritingBrief, err)
	}
	if kept, err := save(nil); err != nil || kept.WritingBrief != saved.WritingBrief {
		t.Errorf("a save that does not send the brief leaves %q, %v, want it kept", kept.WritingBrief, err)
	}
	for _, bad := range []string{strings.Repeat("ש", MaxWritingBrief+1), "bell\a"} {
		var v ValidationError
		if _, err := save(&bad); !errors.As(err, &v) || v.Field != "writing_brief" {
			t.Errorf("save of %d characters = %v, want a validation error on writing_brief", len([]rune(bad)), err)
		}
	}
	if long, err := save(new(strings.Repeat("ש", MaxWritingBrief))); err != nil || len([]rune(long.WritingBrief)) != MaxWritingBrief {
		t.Errorf("a brief at the limit = %v, want it saved", err)
	}
	if cleared, err := save(new("")); err != nil || cleared.WritingBrief != "" {
		t.Errorf("an empty brief leaves %q, %v, want none", cleared.WritingBrief, err)
	}
}

func TestCommentsSettingsDefaultAndValidation(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Comments.Enabled || len(got.Comments.Types) != 0 || len(got.Comments.BlockedWords) != 0 {
		t.Fatalf("default comments settings = %+v, want off with empty types and blocked words", got.Comments)
	}
	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if pub.Comments.Enabled || len(pub.Comments.Types) != 0 {
		t.Fatalf("default public comments settings = %+v, want off with empty types", pub.Comments)
	}

	post := model.Type{Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "newspaper", URLPattern: "/blog/{slug}", ListColumns: []string{"title"}}
	note := post
	note.Key = "event"
	note.URLPattern = ""
	m, err := model.New(post, note)
	if err != nil {
		t.Fatal(err)
	}
	store = store.WithModel(m)
	_, err = store.Put(ctx, uuid.Nil, Input{Comments: &CommentsInput{Enabled: new(true), Types: []string{"event"}, BlockedWords: []string{}}})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "comments.types" {
		t.Fatalf("type without public pages error = %v, want ValidationError on comments.types", err)
	}

	valid := &CommentsInput{Enabled: new(true), Types: []string{"post"}, BlockedWords: []string{"spam word"}}
	got, err = store.Put(ctx, uuid.Nil, Input{Comments: valid})
	if err != nil {
		t.Fatalf("put valid comments settings: %v", err)
	}
	if !got.Comments.Enabled || !reflect.DeepEqual(got.Comments.Types, []string{"post"}) || !reflect.DeepEqual(got.Comments.BlockedWords, []string{"spam word"}) {
		t.Fatalf("saved comments settings = %+v", got.Comments)
	}
	pub, err = store.Public(ctx)
	if err != nil {
		t.Fatalf("public after save: %v", err)
	}
	if !pub.Comments.Enabled || !reflect.DeepEqual(pub.Comments.Types, []string{"post"}) {
		t.Fatalf("public comments settings = %+v", pub.Comments)
	}
}
