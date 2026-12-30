package main

import (
	"testing"
	"time"

	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func TestNewPublishersStaticMemoryKeepsRedirectCacheInvalidationFirst(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode:  "static",
		PageCache:       "memory",
		Publishers:      []string{"static"},
		RenderOriginURL: "http://renderer.test",
	}, nil, nil, nil, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want cache plus static", len(publishers))
	}
	if _, ok := publishers[0].(sitecache.CachePublisher); !ok {
		t.Fatalf("first publisher = %T, want sitecache.CachePublisher", publishers[0])
	}
	static, ok := publishers[1].(*deploy.StaticPublisher)
	if !ok {
		t.Fatalf("second publisher = %T, want *deploy.StaticPublisher", publishers[1])
	}
	if static.RendererOrigin != "http://renderer.test" {
		t.Fatalf("static publisher renderer origin = %q, want http://renderer.test", static.RendererOrigin)
	}
}

func TestNewPublishersStaticMemoryDoesNotDuplicateConfiguredCache(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "memory",
		Publishers:     []string{"cache", "static"},
	}, nil, nil, nil, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want one cache publisher and one static publisher", len(publishers))
	}
}

func TestNewPublishersStaticWithoutMemoryCacheStillReloadsRedirects(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "off",
		Publishers:     []string{"static"},
	}, nil, nil, nil, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want cache plus static", len(publishers))
	}
	if _, ok := publishers[0].(sitecache.CachePublisher); !ok {
		t.Fatalf("first publisher = %T, want sitecache.CachePublisher", publishers[0])
	}
	if _, ok := publishers[1].(*deploy.StaticPublisher); !ok {
		t.Fatalf("second publisher = %T, want *deploy.StaticPublisher", publishers[1])
	}
}

func TestNewPublishersLiveWebhookUsesTheDeployHookStore(t *testing.T) {
	hooks := deploy.NewHookStore(nil, nil, []deploy.HookConfig{{Name: "default", URL: "https://example.test/hook"}})
	publishers := newPublishers(config.Config{
		SiteRenderMode: "live",
		PageCache:      "off",
		Publishers:     []string{"webhook"},
		DeployHooks:    []config.DeployHook{{Name: "default", URL: "https://example.test/hook"}},
	}, nil, nil, hooks, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want cache plus hooks", len(publishers))
	}
	if _, ok := publishers[0].(sitecache.CachePublisher); !ok {
		t.Fatalf("first publisher = %T, want sitecache.CachePublisher", publishers[0])
	}
	if publishers[1] != hooks {
		t.Fatalf("second publisher = %T, want the deploy hook store", publishers[1])
	}
}

func TestNewPublishersStaticReadsStorageUnlessMediaHasAPublicURL(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	withStorage := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "memory",
		Publishers:     []string{"static"},
	}, nil, nil, nil, driver)
	static, ok := withStorage[1].(*deploy.StaticPublisher)
	if !ok {
		t.Fatalf("second publisher = %T, want *deploy.StaticPublisher", withStorage[1])
	}
	if static.Media != driver {
		t.Fatalf("static publisher media = %T, want the media driver", static.Media)
	}

	public := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "memory",
		Publishers:     []string{"static"},
		MediaPublicURL: "https://media.example.com/base",
	}, nil, nil, nil, driver)
	static, ok = public[1].(*deploy.StaticPublisher)
	if !ok {
		t.Fatalf("second publisher = %T, want *deploy.StaticPublisher", public[1])
	}
	if static.Media != nil {
		t.Fatalf("static publisher media = %T with MEDIA_PUBLIC_URL, want nil", static.Media)
	}
}

func TestNewPublishersRunsPagesAfterStatic(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static", PageCache: "off", Publishers: []string{"pages", "static"},
		StaticOutputDir: "out", WebDir: "web", StaticBuildTimeout: 1,
		CloudflareAccountID: "account", CloudflareAPIToken: "token", CloudflarePagesProject: "site", CloudflarePagesBranch: "main",
		SiteURL: "https://site.example",
	}, nil, nil, nil, nil)

	if len(publishers) != 3 {
		t.Fatalf("publishers len = %d, want cache, static and pages", len(publishers))
	}
	if _, ok := publishers[1].(*deploy.StaticPublisher); !ok {
		t.Fatalf("second publisher = %T, want *deploy.StaticPublisher", publishers[1])
	}
	pages, ok := publishers[2].(*deploy.PagesPublisher)
	if !ok {
		t.Fatalf("third publisher = %T, want *deploy.PagesPublisher", publishers[2])
	}
	if pages.OutputDir != "out" || pages.WebDir != "web" || pages.AccountID != "account" || pages.Token != "token" || pages.Project != "site" || pages.Branch != "main" || pages.SiteURL != "https://site.example" {
		t.Fatalf("pages publisher = %+v, want the Cloudflare Pages settings", pages)
	}
}

func TestNewPublishersWiresTheStoredHostConnection(t *testing.T) {
	pool := testdb.Open(t)
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static", PageCache: "off", Publishers: []string{"pages", "static"},
		StaticOutputDir: "out", WebDir: "web", StaticBuildTimeout: 1,
		SessionEncryptionKey: "test session encryption key",
		SiteURL:              "https://site.example",
	}, pool, nil, nil, nil)

	pages, ok := publishers[2].(*deploy.PagesPublisher)
	if !ok {
		t.Fatalf("third publisher = %T, want *deploy.PagesPublisher", publishers[2])
	}
	if pages.Connections == nil {
		t.Fatal("pages publisher has no stored-connection source")
	}
}

func TestAPublishByHandIsForTheEnvironmentConnectionWhenThereIsOne(t *testing.T) {
	cfg := config.Config{
		Publishers: []string{"static", "pages"}, DeployDebounce: time.Minute,
		CloudflareAccountID: "account-1", CloudflareAPIToken: "token-1", CloudflarePagesProject: "site-one",
	}
	if got, want := deploySettings(cfg), (deploy.Settings{Debounce: time.Minute, HostFromEnvironment: true}); got != want {
		t.Errorf("settings with an environment connection = %+v, want %+v", got, want)
	}
	cfg.CloudflareAccountID, cfg.CloudflareAPIToken, cfg.CloudflarePagesProject = "", "", ""
	if got, want := deploySettings(cfg), (deploy.Settings{Debounce: time.Minute}); got != want {
		t.Errorf("settings without one = %+v, want %+v", got, want)
	}
}

func TestOnlyACompleteEnvironmentConnectionWithThePagesPublisherIsShown(t *testing.T) {
	complete := config.Config{
		Publishers:          []string{"static", "pages"},
		CloudflareAccountID: "account-1", CloudflareAPIToken: "token-1", CloudflarePagesProject: "site-one",
	}
	for _, tc := range []struct {
		name   string
		change func(*config.Config)
		want   *deploy.HostEnvironment
	}{
		{"complete", func(*config.Config) {}, &deploy.HostEnvironment{Kind: "cloudflare", Project: "site-one"}},
		{"no account id", func(c *config.Config) { c.CloudflareAccountID = "" }, nil},
		{"no token", func(c *config.Config) { c.CloudflareAPIToken = "" }, nil},
		{"no project", func(c *config.Config) { c.CloudflarePagesProject = "" }, nil},
		{"without the pages publisher", func(c *config.Config) { c.Publishers = []string{"static"} }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := complete
			tc.change(&cfg)
			got := publishingHostEnvironment(cfg)
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Errorf("environment connection = %+v, want %+v", got, tc.want)
			}
			if on := deploySettings(cfg).HostFromEnvironment; on != (tc.want != nil) {
				t.Errorf("a publish by hand is for the environment connection = %v, want %v", on, tc.want != nil)
			}
		})
	}
}
