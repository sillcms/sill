// Package db opens the PostgreSQL pool and applies migrations.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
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

// migrationAttempts bounds how often Migrate runs into a lock timeout or a
// deadlock before it gives up. Queries queued behind the migration run in the pause between two.
const migrationAttempts = 5

// Migrate applies the CMS schema (goose) and River's job tables. Missing
// lower-numbered migrations are applied too: branches built in parallel each
// add a migration, so a database can meet them out of order.
//
// One caller migrates a database at a time; the others wait up to 5 minutes and
// then find nothing left to apply. A migration that waits 5 seconds for a table
// lock is rolled back and tried again, so it never holds up the site's queries
// on that table for longer. So is one that PostgreSQL ends to break a deadlock,
// such as with a save on a server that still runs. Migrate uses one connection of pool at a time.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()

	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	session, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
	if err != nil {
		return err
	}
	locker := migrationLocker{session}
	cms, err := goose.NewProvider(goose.DialectPostgres, sqlDB, files, goose.WithAllowOutofOrder(true), goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("cms migrations: %w", err)
	}
	jobs, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		err := migrateCMS(ctx, cms)
		if err == nil {
			err = migrateJobs(ctx, sqlDB, locker, jobs)
		}
		deadlock := IsDeadlock(err)
		if !deadlock && !IsLockTimeout(err) || attempt == migrationAttempts {
			return err
		}
		if deadlock {
			slog.WarnContext(ctx, "migration deadlocked, trying again", "event", "db.migration_deadlock", "attempt", attempt, "err", err)
		} else {
			slog.WarnContext(ctx, "migration waited too long for a lock, trying again", "event", "db.migration_lock_timeout", "attempt", attempt, "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// migrationLocker holds the migration lock on the connection that runs the
// migrations, so a session that loses the lock can't go on migrating. While it
// is held the connection has the shorter migrationLockTimeout.
type migrationLocker struct{ session lock.SessionLocker }

func (l migrationLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	if err := l.session.SessionLock(ctx, conn); err != nil {
		return fmt.Errorf("wait for another migration: %w", err)
	}
	if err := resetLockTimeout(ctx, conn, migrationLockTimeout); err != nil {
		return errors.Join(err, l.session.SessionUnlock(context.WithoutCancel(ctx), conn))
	}
	return nil
}

func (l migrationLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	if err := errors.Join(resetLockTimeout(ctx, conn, lockTimeout), l.session.SessionUnlock(ctx, conn)); err != nil {
		return fmt.Errorf("release migration lock: %w", err)
	}
	return nil
}

func resetLockTimeout(ctx context.Context, conn *sql.Conn, timeout time.Duration) error {
	return withPgx(conn, func(c *pgx.Conn) error {
		// sessionTimeouts leaves a value alone that is already set for the session.
		if _, err := c.Exec(ctx, `RESET lock_timeout`); err != nil {
			return err
		}
		return sessionTimeouts(timeout)(ctx, c)
	})
}

func withPgx(conn *sql.Conn, fn func(*pgx.Conn) error) error {
	return conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("migration connection is a %T, not pgx", driverConn)
		}
		return fn(c.Conn())
	})
}

func migrateCMS(ctx context.Context, cms *goose.Provider) error {
	applied, err := cms.Up(ctx)
	if partial, ok := errors.AsType[*goose.PartialError](err); ok {
		applied = partial.Applied
	}
	for _, m := range applied {
		slog.InfoContext(ctx, "migration applied", "event", "db.migration_applied", "file", m.Source.Path, "duration_ms", m.Duration.Milliseconds())
	}
	if err != nil {
		return fmt.Errorf("cms migrations: %w", err)
	}
	return nil
}

func migrateJobs(ctx context.Context, sqlDB *sql.DB, locker migrationLocker, jobs *rivermigrate.Migrator[pgx.Tx]) (err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := locker.SessionLock(ctx, conn); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, locker.SessionUnlock(context.WithoutCancel(ctx), conn)) }()

	for {
		var applied []rivermigrate.MigrateVersion
		err := withPgx(conn, func(c *pgx.Conn) error {
			return pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
				// Migrate would take other connections of the pool, without the lock.
				// MigrateTx is deprecated because some versions can't share a
				// transaction; each gets its own here.
				res, err := jobs.MigrateTx(ctx, tx, rivermigrate.DirectionUp, &rivermigrate.MigrateOpts{MaxSteps: 1}) //nolint:staticcheck // see above
				if err != nil {
					return err
				}
				applied = res.Versions
				return nil
			})
		})
		if err != nil {
			return fmt.Errorf("river migrations: %w", err)
		}
		if len(applied) == 0 {
			return nil
		}
		for _, v := range applied {
			slog.InfoContext(ctx, "migration applied", "event", "db.migration_applied", "file", fmt.Sprintf("river/%03d", v.Version), "duration_ms", v.Duration.Milliseconds())
		}
	}
}
