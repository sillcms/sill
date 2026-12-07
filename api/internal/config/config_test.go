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
	if cfg.SiteListenAddr != ":8080" || cfg.RenderOriginURL != "http://localhost:4321" {
		t.Fatalf("front door defaults = %q %q", cfg.SiteListenAddr, cfg.RenderOriginURL)
	}
	if cfg.PageCache != "memory" || cfg.PageCacheMaxMB != 256 || cfg.PageCacheTTL != time.Minute {
		t.Fatalf("cache defaults = %q %d %s", cfg.PageCache, cfg.PageCacheMaxMB, cfg.PageCacheTTL)
	}
	if len(cfg.Publishers) != 1 || cfg.Publishers[0] != "cache" {
		t.Fatalf("publisher defaults = %#v", cfg.Publishers)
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
