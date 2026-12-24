package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrTimeout means PostgreSQL ended a query at the limit ReadWithin gave it.
var ErrTimeout = errors.New("query timed out")

// ReadWithin runs one query under a statement timeout and returns what read
// makes of its rows. The limit goes out with the query in one batch, which costs
// no extra round trip, and ends with the batch's own transaction. It covers
// planning and running the query, but not the first parse on a new connection.
func ReadWithin[T any](ctx context.Context, pool *pgxpool.Pool, limit time.Duration, read func(pgx.Rows, error) (T, error), sql string, args ...any) (T, error) {
	batch := &pgx.Batch{}
	batch.Queue(`SELECT set_config('statement_timeout', $1, true)`, milliseconds(limit))
	batch.Queue(sql, args...)
	results := pool.SendBatch(ctx, batch)
	var out T
	_, err := results.Exec()
	if err == nil {
		out, err = read(results.Query())
	}
	if closeErr := results.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		var zero T
		if SQLState(err) == "57014" && ctx.Err() == nil {
			return zero, ErrTimeout
		}
		return zero, err
	}
	return out, nil
}
