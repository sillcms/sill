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
	}, nil, deploy.Settings{})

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
	}, nil, deploy.Settings{})

	if len(publishers) != 2 {
		t.Fatalf("publishers len = %d, want one cache publisher and one static publisher", len(publishers))
	}
}

func TestNewPublishersStaticWithoutMemoryCacheUsesOnlyConfiguredPublishers(t *testing.T) {
	publishers := newPublishers(config.Config{
		SiteRenderMode: "static",
		PageCache:      "off",
		Publishers:     []string{"static"},
	}, nil, deploy.Settings{})

	if len(publishers) != 1 {
		t.Fatalf("publishers len = %d, want only static", len(publishers))
	}
	if _, ok := publishers[0].(*deploy.StaticPublisher); !ok {
		t.Fatalf("publisher = %T, want *deploy.StaticPublisher", publishers[0])
	}
}
