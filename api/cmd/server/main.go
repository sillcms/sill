// Command server runs the CMS API and its background workers.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	"gocms/api/internal/redirects"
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
	workers := river.NewWorkers()
	river.AddWorker(workers, deploy.NewWorker(pool, settings))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{"deploy": {MaxWorkers: 1}},
		Workers: workers,
	})
	if err != nil {
		log.Fatalf("river: %v", err)
	}
	if err := jobs.Start(ctx); err != nil {
		log.Fatalf("river start: %v", err)
	}

	notifier := deploy.NewNotifier(jobs, settings)
	redirectStore := redirects.NewStore(pool, notifier)
	app := httpapi.New(httpapi.Deps{
		Pool:        pool,
		Store:       content.NewStore(pool, notifier),
		Redirects:   redirectStore,
		Auth:        auth.NewStore(pool),
		Deploys:     notifier,
		PublicToken: cfg.PublicToken,
	})

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = app.ShutdownWithContext(shutdown)
		_ = jobs.Stop(shutdown)
	}()

	if cfg.DeployHookURL == "" {
		log.Print("DEPLOY_HOOK_URL not set: publishes will not trigger a static deploy")
	}
	if err := app.Listen(cfg.ListenAddr); err != nil {
		log.Printf("server stopped: %v", err)
	}
}
