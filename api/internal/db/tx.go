package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Beginner opens a transaction; *pgxpool.Pool, *pgx.Conn and pgx.Tx satisfy it.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// InTx runs fn in a transaction and commits when fn returns no error. Any
// error from fn or from the commit rolls the transaction back, and the zero T
// is returned with it. A write that returns nothing calls pgx.BeginFunc
// directly; InTx is that call for a write that returns a value.
//
// Transactions lock in one order, so that two of them never wait for each
// other: the comment moderation advisory lock (comments.LockModerationTx),
// then scheduling (auth.LockSchedulingTx), releases, languages
// (redirects.LockAddressesTx), entries, working drafts, media, terms, users.
// Within a table, rows are locked by id, and a write that touches several entries
// locks them all before the first change, FOR NO KEY UPDATE: a row that only
// names an entry, such as a menu item, need not wait.
// A foreign key counts: writing a row that names a user locks that user. A write
// that needs only some of these skips the others but keeps the order.
func InTx[T any](ctx context.Context, b Beginner, fn func(pgx.Tx) (T, error)) (T, error) {
	var out T
	err := pgx.BeginFunc(ctx, b, func(tx pgx.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// AllowSlowWorkTx lets tx sit idle while its caller does slow work, such as a
// storage write, between queries. It lasts until the transaction ends, and
// PostgreSQL then sets no limit, so work that can stall needs a deadline on ctx.
func AllowSlowWorkTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`)
	return err
}
