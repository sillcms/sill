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
	}, nil, deploy.Settings{}, nil)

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
	}, nil, deploy.Settings{}, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want one cache publisher and one static publisher", len(publishers))
	}
}

func TestNewPublishersStaticWithoutMemoryCacheStillReloadsRedirects(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "off",
		Publishers:     []string{"static"},
	}, nil, deploy.Settings{}, nil)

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

func TestNewPublishersLiveWebhookWithoutPageCacheStillReloadsRedirects(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "live",
		PageCache:      "off",
		Publishers:     []string{"webhook"},
	}, nil, deploy.Settings{}, nil)

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want cache plus webhook", len(publishers))
	}
	if _, ok := publishers[0].(sitecache.CachePublisher); !ok {
		t.Fatalf("first publisher = %T, want sitecache.CachePublisher", publishers[0])
	}
	if _, ok := publishers[1].(*deploy.WebhookPublisher); !ok {
		t.Fatalf("second publisher = %T, want *deploy.WebhookPublisher", publishers[1])
	}
}
