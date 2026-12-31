package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/purgeurls"
	sitesettings "gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
)

func newPublishers(cfg config.Config, pool *pgxpool.Pool, staticActive deploy.ModeReader, hookStore *deploy.HookStore, mediaDriver storage.Driver) []deploy.Publisher {
	hostConnections := hostConnectionsFor(cfg, pool)
	publishers := make([]deploy.Publisher, 0, len(cfg.Publishers)+1)
	// The redirect cache is invalidated by cache-purge notifications even when
	// page caching is off or the cache publisher is not configured.
	publishers = append(publishers, sitecache.CachePublisher{Pool: pool})
	var staticPublisher *deploy.StaticPublisher
	var pagesPublisher *deploy.PagesPublisher
	for _, name := range cfg.Publishers {
		switch name {
		case "static":
			if cfg.MediaPublicURL != "" {
				mediaDriver = nil
			}
			staticPublisher = &deploy.StaticPublisher{
				Pool: pool, OutputDir: cfg.StaticOutputDir, WebDir: cfg.WebDir,
				BuildCmd: cfg.StaticBuildCmd, Timeout: cfg.StaticBuildTimeout,
				APIURL: cfg.CMSAPIURL, RendererOrigin: cfg.RenderOriginURL, Active: staticActive, Media: mediaDriver,
			}
		case "pages":
			pagesPublisher = &deploy.PagesPublisher{
				OutputDir: cfg.StaticOutputDir, WebDir: cfg.WebDir,
				AccountID: cfg.CloudflareAccountID, Token: string(cfg.CloudflareAPIToken),
				Project: cfg.CloudflarePagesProject, Branch: cfg.CloudflarePagesBranch,
				SiteURL: cfg.SiteURL, Active: staticActive, Connections: hostConnections,
				Host: deploy.NewCloudflareHost(nil), Hosts: deploy.DefaultPublishingHosts(),
			}
		}
	}
	if staticPublisher != nil {
		publishers = append(publishers, staticPublisher)
	}
	if pagesPublisher != nil {
		publishers = append(publishers, pagesPublisher)
	}
	if hookStore != nil && len(cfg.DeployHooks) > 0 {
		publishers = append(publishers, hookStore)
	}
	if slices.Contains(cfg.Publishers, "cdn") {
		// Last, so the CDN refetches only after a static build has switched over.
		publishers = append(publishers, cdnPublisher(cfg, pool, staticActive))
	}
	return publishers
}

// cdnPublisher purges the same tags the front door's own cache drops, or the
// URLs of the pages carrying them. A static publish rebuilds every page.
func cdnPublisher(cfg config.Config, pool *pgxpool.Pool, staticActive deploy.ModeReader) deploy.Publisher {
	cdn := deploy.NewCDNPurgePublisher(cdnPurgeSettings(cfg, pool))
	static := slices.Contains(cfg.Publishers, "static")
	urls := cfg.CDNPurgeMode == "urls"
	return deploy.PublisherFunc(func(ctx context.Context, event deploy.PublishEvent) error {
		if !urls {
			// Only a URL purge reads media-file tags; no response carries one.
			event.Tags = slices.DeleteFunc(slices.Clone(event.Tags), isMediaFileTag)
		}
		if pool != nil {
			// An unreadable flag purges: a needless purge is only slower.
			if on, err := sitesettings.CDNPurgeEnabled(ctx, pool); err == nil && !on {
				// Deleted or replaced media still go: the CDN keeps a public
				// image for a year, and Clear cache does not reach it.
				event.Tags = slices.DeleteFunc(slices.Clone(event.Tags), func(tag string) bool {
					return !strings.HasPrefix(tag, "media:") && !isMediaFileTag(tag)
				})
				if len(event.Tags) == 0 {
					slog.InfoContext(ctx, "cdn purge skipped", "event", "deploy.cdn_purge_skipped")
					return nil
				}
				// A page over the tag header's limit shows the fallback tag alone.
				event.Tags = append(event.Tags, sitecache.CDNFallbackTag)
				return cdn.Publish(ctx, event)
			}
		}
		if event.PathsOnly() {
			// A page whose tag list fell back to every-publish cannot be told
			// apart at the CDN, so an address purge has to drop that tag too.
			if len(event.Tags) > 0 {
				event.Tags = append(event.Tags, sitecache.CDNFallbackTag)
			}
			return cdn.Publish(ctx, event)
		}
		event.Tags = append(sitecache.PublishTags(event.Tags), sitecache.CDNFallbackTag)
		if static {
			// Like StaticPublisher, no mode check means always static. An
			// unreadable mode purges site too: a wider purge is only slower.
			active := true
			if staticActive != nil {
				a, err := staticActive(ctx, pool)
				active = a || err != nil
			}
			if active {
				event.Tags = append(event.Tags, "site")
			}
		}
		return cdn.Publish(ctx, event)
	})
}

// cdnConnectionTest purges one tag or URL that no page carries, so Settings >
// Cache can check the CDN credentials. It is nil when no CDN is configured.
func cdnConnectionTest(cfg config.Config) func(context.Context) error {
	if !slices.Contains(cfg.Publishers, "cdn") {
		return nil
	}
	cdn := deploy.NewCDNPurgePublisher(cdnPurgeSettings(cfg, nil))
	item := "sill-connection-test"
	if cfg.CDNPurgeMode == "urls" {
		item = strings.TrimSuffix(cfg.SiteURL, "/") + "/sill-connection-test/"
	}
	return func(ctx context.Context) error { return cdn.Test(ctx, item) }
}

func cdnPurgeSettings(cfg config.Config, pool *pgxpool.Pool) deploy.CDNPurgeSettings {
	settings := deploy.CDNPurgeSettings{
		URL: cfg.CDNPurgeURL, Method: cfg.CDNPurgeMethod,
		AuthHeader: cfg.CDNPurgeAuthHeader, Auth: cfg.CDNPurgeAuth, Field: cfg.CDNPurgeField,
		Batch: cfg.CDNPurgeBatch,
	}
	if cfg.CDNPurgeMode == "urls" {
		settings.MaxURLs, settings.PurgeAllURL, settings.PurgeAllBody = cfg.CDNPurgeMaxURLs, cfg.CDNPurgeAllURL, cfg.CDNPurgeAllBody
		var mediaURL func(string) string
		if cfg.MediaDriver == "s3" && cfg.MediaPublicURL != "" {
			mediaURL = func(key string) string { return storage.PublicObjectURL(cfg.MediaPublicURL, cfg.MediaS3Prefix, key) }
		}
		settings.URLs = func(ctx context.Context, tags []string) ([]string, error) {
			return purgeurls.Expand(ctx, pool, cfg.SiteURL, mediaURL, tags)
		}
	}
	return settings
}

// cdnTagHeader names the response header that carries page tags to the CDN, so
// the cdn publisher can purge by tag; without a tag purge no header is sent.
func cdnTagHeader(cfg config.Config) string {
	if !slices.Contains(cfg.Publishers, "cdn") || cfg.CDNPurgeMode == "urls" {
		return ""
	}
	return cfg.CDNTagHeader
}

// isMediaFileTag reports whether tag names a stored file (media-file:<key> or
// media-file-version:<version>:<key>), which only a URL purge can use.
func isMediaFileTag(tag string) bool {
	return strings.HasPrefix(tag, media.FileTagPrefix) || strings.HasPrefix(tag, media.FileVersionTagPrefix)
}

// hostConnectionsFor opens the admin-saved host connection store. The derived
// key cannot fail once the configured secret is non-empty.
func hostConnectionsFor(cfg config.Config, pool *pgxpool.Pool) *deploy.HostConnectionStore {
	if pool == nil || cfg.SessionEncryptionKey == "" {
		return nil
	}
	connections, err := deploy.NewHostConnectionStore(pool, string(cfg.SessionEncryptionKey))
	if err != nil {
		panic("host connection sealing key: " + err.Error())
	}
	return connections
}

// deploySettings are the settings publishes are queued and run with.
func deploySettings(cfg config.Config) deploy.Settings {
	return deploy.Settings{Debounce: cfg.DeployDebounce, HostFromEnvironment: publishingHostEnvironment(cfg) != nil}
}

// publishingHostEnvironment describes the Cloudflare connection in the process
// environment. It is nil unless the connection is complete and the pages
// publisher that uses it is on: configuration loading rejects a partial one
// only when that publisher is on.
func publishingHostEnvironment(cfg config.Config) *deploy.HostEnvironment {
	if cfg.CloudflareAccountID == "" || cfg.CloudflareAPIToken == "" || cfg.CloudflarePagesProject == "" || !slices.Contains(cfg.Publishers, "pages") {
		return nil
	}
	return &deploy.HostEnvironment{Kind: "cloudflare", Project: cfg.CloudflarePagesProject}
}
