package main

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/sitecache"
)

func newPublishers(cfg config.Config, pool *pgxpool.Pool, settings deploy.Settings) []deploy.Publisher {
	publishers := make([]deploy.Publisher, 0, len(cfg.Publishers)+1)
	staticNeedsCacheNotify := cfg.SiteRenderMode == "static" && cfg.PageCache == "memory"
	if staticNeedsCacheNotify {
		// The redirect cache is invalidated by cache-purge notifications even
		// though static mode never serves pages from the page cache.
		publishers = append(publishers, sitecache.CachePublisher{Pool: pool})
	}
	for _, name := range cfg.Publishers {
		switch name {
		case "cache":
			if !staticNeedsCacheNotify {
				publishers = append(publishers, sitecache.CachePublisher{Pool: pool})
			}
		case "webhook":
			publishers = append(publishers, deploy.NewWebhookPublisher(settings))
		case "static":
			publishers = append(publishers, &deploy.StaticPublisher{
				Pool: pool, OutputDir: cfg.StaticOutputDir, WebDir: cfg.WebDir,
				BuildCmd: cfg.StaticBuildCmd, Timeout: cfg.StaticBuildTimeout,
				APIURL: cfg.CMSAPIURL, PublicToken: string(cfg.PublicToken),
			})
		}
	}
	return publishers
}
