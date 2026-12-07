package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteListenAddr != ":8080" || cfg.RenderOriginURL != "http://localhost:4321" || cfg.SiteURL != "http://localhost:8080" {
		t.Fatalf("front door defaults = %q %q %q", cfg.SiteListenAddr, cfg.RenderOriginURL, cfg.SiteURL)
	}
	if cfg.CMSSigningKey != "" {
		t.Fatalf("CMS signing key default = %q, want empty", cfg.CMSSigningKey)
	}
	if cfg.PageCache != "memory" || cfg.PageCacheMaxMB != 256 || cfg.PageCacheTTL != time.Minute {
		t.Fatalf("cache defaults = %q %d %s", cfg.PageCache, cfg.PageCacheMaxMB, cfg.PageCacheTTL)
	}
	if len(cfg.Publishers) != 1 || cfg.Publishers[0] != "cache" {
		t.Fatalf("publisher defaults = %#v", cfg.Publishers)
	}
	if cfg.SiteRenderMode != "live" || cfg.StaticOutputDir != "./data/site" || cfg.WebDir != "../web" {
		t.Fatalf("static mode defaults = %q %q %q", cfg.SiteRenderMode, cfg.StaticOutputDir, cfg.WebDir)
	}
	if cfg.StaticBuildCmd != "bun run build" || cfg.StaticBuildTimeout != 10*time.Minute || cfg.CMSAPIURL != "http://localhost:8795" {
		t.Fatalf("static build defaults = %q %s %q", cfg.StaticBuildCmd, cfg.StaticBuildTimeout, cfg.CMSAPIURL)
	}
	if cfg.SiteURL != "http://localhost:8080" || cfg.PublicAPIRate != 120 || len(cfg.TrustedProxies) != 0 {
		t.Fatalf("public API defaults = %q %d %#v", cfg.SiteURL, cfg.PublicAPIRate, cfg.TrustedProxies)
	}
}

func TestLoadParsesPublishersAndCacheSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("PAGE_CACHE", "off")
	t.Setenv("PAGE_CACHE_MAX_MB", "32")
	t.Setenv("PAGE_CACHE_TTL", "2m30s")
	t.Setenv("PUBLISHERS", "cache, webhook")
	t.Setenv("DEPLOY_HOOK_URL", "https://example.test/hook")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PageCache != "off" || cfg.PageCacheMaxMB != 32 || cfg.PageCacheTTL != 150*time.Second {
		t.Fatalf("cache settings = %q %d %s", cfg.PageCache, cfg.PageCacheMaxMB, cfg.PageCacheTTL)
	}
	if len(cfg.Publishers) != 2 || cfg.Publishers[0] != "cache" || cfg.Publishers[1] != "webhook" {
		t.Fatalf("publishers = %#v", cfg.Publishers)
	}
}

func TestLoadReadsSiteURLAndSigningKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SITE_URL", "https://site.example")
	t.Setenv("CMS_SIGNING_KEY", "c2VlZA==")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteURL != "https://site.example" || cfg.CMSSigningKey != "c2VlZA==" {
		t.Fatalf("bot auth settings did not load: site URL %q, key loaded %v", cfg.SiteURL, cfg.CMSSigningKey == "c2VlZA==")
	}
}

func TestLoadRejectsPageCacheTTLBelowOneSecond(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("PAGE_CACHE_TTL", "500ms")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with PAGE_CACHE_TTL below one second")
	}
}

func TestLoadRejectsWebhookWithoutHookURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("PUBLISHERS", "webhook")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with webhook publisher and no DEPLOY_HOOK_URL")
	}
}

func TestLoadStaticModeSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SITE_RENDER_MODE", "static")
	t.Setenv("PUBLISHERS", "static,cache")
	t.Setenv("STATIC_OUTPUT_DIR", "/tmp/site-output")
	t.Setenv("WEB_DIR", "/srv/web")
	t.Setenv("STATIC_BUILD_CMD", "./build-site.sh")
	t.Setenv("STATIC_BUILD_TIMEOUT", "2m30s")
	t.Setenv("CMS_API_URL", "http://localhost:9999")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteRenderMode != "static" || cfg.StaticOutputDir != "/tmp/site-output" || cfg.WebDir != "/srv/web" {
		t.Fatalf("static mode settings = %q %q %q", cfg.SiteRenderMode, cfg.StaticOutputDir, cfg.WebDir)
	}
	if cfg.StaticBuildCmd != "./build-site.sh" || cfg.StaticBuildTimeout != 150*time.Second || cfg.CMSAPIURL != "http://localhost:9999" {
		t.Fatalf("static build settings = %q %s %q", cfg.StaticBuildCmd, cfg.StaticBuildTimeout, cfg.CMSAPIURL)
	}
}

func TestLoadRejectsStaticModeWithoutStaticPublisher(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SITE_RENDER_MODE", "static")
	t.Setenv("PUBLISHERS", "cache")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded in static mode without the static publisher")
	}
}

func TestLoadRejectsUnknownRenderMode(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SITE_RENDER_MODE", "hybrid")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with an unknown SITE_RENDER_MODE")
	}
}

func TestLoadParsesPublicAPISettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SITE_URL", "https://www.example.test")
	t.Setenv("PUBLIC_API_RATE", "12")
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8, 192.168.1.1/32")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteURL != "https://www.example.test" || cfg.PublicAPIRate != 12 {
		t.Fatalf("public API settings = %q %d", cfg.SiteURL, cfg.PublicAPIRate)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0] != "10.0.0.0/8" || cfg.TrustedProxies[1] != "192.168.1.1/32" {
		t.Fatalf("trusted proxies = %#v", cfg.TrustedProxies)
	}
}

func TestLoadRejectsInvalidPublicAPISettings(t *testing.T) {
	for name, env := range map[string]string{
		"SITE_URL":        "not-a-url",
		"PUBLIC_API_RATE": "-1",
		"TRUSTED_PROXIES": "10.0.0.1",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PUBLIC_TOKEN", "1234567890123456")
			t.Setenv(name, env)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with %s=%q", name, env)
			}
		})
	}
}
