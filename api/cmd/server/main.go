// Command server runs the CMS API and its background workers.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
)

func main() {
	_ = godotenv.Load("../.env")
	_ = godotenv.Load(".env")
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	settings := deploy.Settings{HookURL: cfg.DeployHookURL, HookSecret: cfg.DeployHookSecret, Debounce: cfg.DeployDebounce}
	publishers := newPublishers(cfg, pool, settings)
	workers := river.NewWorkers()
	river.AddWorker(workers, deploy.NewWorker(pool, settings, publishers...))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		PeriodicJobs: []*river.PeriodicJob{scheduler.PeriodicJob()},
		Queues:       map[string]river.QueueConfig{"deploy": {MaxWorkers: 1}},
		Workers:      workers,
	})
	if err != nil {
		log.Fatalf("river: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, settings)
	river.AddWorker(workers, scheduler.NewWorker(pool, notifier))
	if err := jobs.Start(ctx); err != nil {
		log.Fatalf("river start: %v", err)
	}

	redirectStore := redirects.NewStore(pool, notifier)
	var redirectLookup sitecache.RedirectLookup = redirectStore
	var redirectCache *sitecache.RedirectCache
	if cfg.PageCache == "memory" {
		redirectCache, err = sitecache.NewRedirectCache(ctx, redirectStore)
		if err != nil {
			log.Fatalf("redirect cache: %v", err)
		}
		redirectLookup = redirectCache
		go redirectCache.Run(ctx, func(err error) {
			log.Printf("redirect cache reload: %v", err)
		})
	}

	cacheStore, err := sitecache.OpenStore(cfg.PageCache, cfg.PageCacheMaxMB)
	if err != nil {
		log.Fatalf("page cache: %v", err)
	}
	defer func() { _ = cacheStore.Close() }()
	if cfg.PageCache == "memory" {
		listener := &sitecache.NotifyListener{
			Pool: pool, Store: cacheStore, Redirects: redirectCache,
			OnError: func(err error) { log.Printf("redirect cache reload after purge: %v", err) },
		}
		go func() {
			if err := listener.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("page cache listener stopped: %v", err)
			}
		}()
	}

	mediaDriver, err := storage.NewLocal(cfg.MediaDir)
	if err != nil {
		log.Fatalf("media storage: %v", err)
	}
	mediaStore := media.NewStore(pool, mediaDriver, notifier)
	menuStore := menus.NewStore(pool, notifier)
	siteConfig := sitecache.Config{
		Origin:    cfg.RenderOriginURL,
		Cache:     cacheStore,
		Redirects: redirectLookup,
		NotFound:  redirectStore,
		CacheTTL:  cfg.PageCacheTTL,
		Media:     mediaDriver,
	}
	if cfg.SiteRenderMode == "static" {
		siteConfig.StaticDir = cfg.StaticOutputDir
	}
	siteApp, err := sitecache.NewApp(siteConfig)
	if err != nil {
		log.Fatalf("site front door: %v", err)
	}
	app := httpapi.New(httpapi.Deps{
		Pool:          pool,
		Store:         content.NewStore(pool, notifier),
		Redirects:     redirectStore,
		Auth:          auth.NewStore(pool),
		Deploys:       notifier,
		PublicToken:   cfg.PublicToken,
		Media:         mediaStore,
		MediaMaxBytes: int64(cfg.MediaMaxMB) << 20,
		Menus:         menuStore,
		Terms:         terms.NewStore(pool, notifier),
	})
	if cfg.SiteRenderMode == "static" {
		app.Hooks().OnListen(func(fiber.ListenData) error {
			if _, err := os.Stat(filepath.Join(cfg.StaticOutputDir, "current")); err != nil {
				if err := notifier.Trigger(ctx); err != nil {
					log.Printf("queue initial static build: %v", err)
				}
			}
			return nil
		})
	}

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = app.ShutdownWithContext(shutdown)
		_ = siteApp.ShutdownWithContext(shutdown)
		_ = jobs.Stop(shutdown)
	}()

	go func() {
		if err := siteApp.Listen(cfg.SiteListenAddr); err != nil && ctx.Err() == nil {
			log.Printf("site front door stopped: %v", err)
		}
	}()
	if err := app.Listen(cfg.ListenAddr); err != nil {
		log.Printf("server stopped: %v", err)
	}
}
