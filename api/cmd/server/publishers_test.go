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

func TestNewPublishersAddsCDNPurgeAndTagHeader(t *testing.T) {
	cfg := config.Config{
		PageCache: "memory", Publishers: []string{"cache", "cdn"},
		CDNPurgeURL: "https://cdn.example/purge", CDNPurgeMethod: "POST", CDNPurgeField: "tags", CDNTagHeader: "Cache-Tag",
	}
	publishers := newPublishers(cfg, nil, deploy.Settings{}, nil)
	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want cache plus cdn", len(publishers))
	}
	if _, ok := publishers[1].(*deploy.CDNPurgePublisher); !ok {
		t.Fatalf("second publisher = %T, want *deploy.CDNPurgePublisher", publishers[1])
	}
	if got := cdnTagHeader(cfg); got != "Cache-Tag" {
		t.Fatalf("cdnTagHeader = %q, want Cache-Tag", got)
	}
	cfg.Publishers = []string{"cache"}
	if got := cdnTagHeader(cfg); got != "" {
		t.Fatalf("cdnTagHeader without the cdn publisher = %q, want empty", got)
	}
}
