// Package db opens the PostgreSQL pool and applies migrations.
package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

//go:embed migrations/*.sql
var migrations embed.FS

// maxConns replaces pgx's default of one connection per CPU (at least 4),
// which the long-held connections (listeners, a static build, a backup) can use
// up on a small host.
const maxConns = 20

const (
	lockTimeout              = 10 * time.Second
	migrationLockTimeout     = 5 * time.Second
	idleInTransactionTimeout = 60 * time.Second
)

// Open connects a pool to url. Pool settings (pool_max_conns and the like) and
// session timeouts that url leaves out get Sill's defaults: a statement gives up
// after waiting 10 seconds for a lock, and PostgreSQL ends a session that sits
// idle in a transaction for 60 seconds.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(url)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

func poolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	// pgxpool removes its own settings from the parsed config; pgx keeps them.
	conn, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	set := conn.RuntimeParams
	if _, ok := set["pool_max_conns"]; !ok {
		cfg.MaxConns = max(maxConns, cfg.MinConns)
	}
	if _, ok := set["pool_max_conn_idle_time"]; !ok {
		cfg.MaxConnIdleTime = 5 * time.Minute
	}
	if _, ok := set["pool_max_conn_lifetime_jitter"]; !ok {
		cfg.MaxConnLifetimeJitter = 10 * time.Minute
	}
	cfg.AfterConnect = sessionTimeouts(lockTimeout)
	return cfg, nil
}

// sessionTimeouts sets the timeouts nobody has set for the session: a value from
// the URL, the role, the database or postgresql.conf stays. They are not startup
// parameters because PgBouncer refuses a connection that sends unknown ones.
func sessionTimeouts(lock time.Duration) func(context.Context, *pgx.Conn) error {
	return func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SELECT set_config(s.name, v.value, false)
			FROM pg_settings s
			JOIN (VALUES ('lock_timeout', $1::text), ('idle_in_transaction_session_timeout', $2::text)) v (name, value)
				ON v.name = s.name
			WHERE s.source = 'default'`, milliseconds(lock), milliseconds(idleInTransactionTimeout))
		if err != nil {
			return fmt.Errorf("set session timeouts: %w", err)
		}
		return nil
	}
}

func milliseconds(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

// migrationAttempts bounds how often Migrate runs into a lock timeout before it
// gives up. Queries queued behind the migration run in the pause between two.
const migrationAttempts = 5

// Migrate applies the CMS schema (goose) and River's job tables. Missing
// lower-numbered migrations are applied too: branches built in parallel each
// add a migration, so a database can meet them out of order.
//
// One caller migrates a database at a time; the others wait up to 5 minutes and
// then find nothing left to apply. A migration that waits 5 seconds for a table
// lock is rolled back and tried again, so it never holds up the site's queries
// on that table for longer.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (err error) {
	// Its own pool, so the shorter lock timeout stays out of the caller's.
	cfg := pool.Config()
	cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns = 4, 0, 0
	cfg.AfterConnect = sessionTimeouts(migrationLockTimeout)
	own, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer own.Close()
	sqlDB := stdlib.OpenDBFromPool(own)
	defer func() { _ = sqlDB.Close() }()

	// Taken here and not by goose, because River's migrations need it too.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
	if err != nil {
		return err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := locker.SessionLock(ctx, conn); err != nil {
		return fmt.Errorf("wait for another migration: %w", err)
	}
	defer func() {
		if unlockErr := locker.SessionUnlock(context.WithoutCancel(ctx), conn); err == nil && unlockErr != nil {
			err = fmt.Errorf("release migration lock: %w", unlockErr)
		}
	}()

	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	cms, err := goose.NewProvider(goose.DialectPostgres, sqlDB, files, goose.WithAllowOutofOrder(true))
	if err != nil {
		return fmt.Errorf("cms migrations: %w", err)
	}
	jobs, err := rivermigrate.New(riverpgxv5.New(own), nil)
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		err := applyMigrations(ctx, cms, jobs)
		if !IsLockTimeout(err) || attempt == migrationAttempts {
			return err
		}
		slog.WarnContext(ctx, "migration waited too long for a lock, trying again", "event", "db.migration_lock_timeout", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func applyMigrations(ctx context.Context, cms *goose.Provider, jobs *rivermigrate.Migrator[pgx.Tx]) error {
	applied, err := cms.Up(ctx)
	if err != nil {
		return fmt.Errorf("cms migrations: %w", err)
	}
	for _, m := range applied {
		slog.InfoContext(ctx, "migration applied", "event", "db.migration_applied", "file", m.Source.Path, "duration_ms", m.Duration.Milliseconds())
	}
	if _, err := jobs.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("river migrations: %w", err)
	}
	return nil
}
