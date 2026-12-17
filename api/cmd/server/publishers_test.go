package main

import (
	"testing"

	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/sitecache"
)

func TestNewPublishersStaticMemoryKeepsRedirectCacheInvalidationFirst(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "memory",
		Publishers:     []string{"static"},
	}, nil, nil, nil)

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

func TestNewPublishersStaticMemoryDoesNotDuplicateConfiguredCache(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "memory",
		Publishers:     []string{"cache", "static"},
	}, nil, nil, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want one cache publisher and one static publisher", len(publishers))
	}
}

func TestNewPublishersStaticWithoutMemoryCacheStillReloadsRedirects(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "off",
		Publishers:     []string{"static"},
	}, nil, nil, nil)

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
	}, nil, nil, hooks)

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
