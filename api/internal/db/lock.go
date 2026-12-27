package db

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LockSession waits until ctx ends for the session advisory lock key, without
// the pool's lock timeout, which also counts for advisory locks. The holder may
// keep it for as long as a build or a backup runs. The returned session holds
// the lock; CloseSession drops it.
func LockSession(ctx context.Context, pool *pgxpool.Pool, key int64) (*pgxpool.Conn, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SET lock_timeout = 0`); err != nil {
		CloseSession(conn)
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		CloseSession(conn)
		return nil, err
	}
	return conn, nil
}

// CloseSession closes conn instead of returning it to the pool, which drops its
// session advisory locks even when unlocking would fail.
func CloseSession(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = conn.Hijack().Close(ctx) // closing the session is the unlock; nothing else to do on error
}

// LockTextTx takes the advisory lock of text among the locks of kind until tx
// ends. Use it when the text comes from outside. Its two-number keys are never
// equal to the one-number keys that the server's own locks use, such as the one
// a backup holds; a one-number hash of the text could be. Two texts with the
// same hash only take turns.
func LockTextTx(ctx context.Context, tx pgx.Tx, kind, text string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`, kind, text)
	return err
}
