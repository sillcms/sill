package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrTimeout means a query ran past the limit ReadWithin gave it.
var ErrTimeout = errors.New("query timed out")

// answerGrace is how long ReadWithin waits past its limit for PostgreSQL to say
// that it ended the query, which leaves the connection usable.
const answerGrace = 100 * time.Millisecond

// ReadWithin runs one query under a time limit and returns what read makes of
// its rows. PostgreSQL keeps the limit as a statement timeout, which goes out
// with the query in one batch, so it costs no round trip, and ends with the
// batch's own transaction.
//
// On a connection that has not run the query before, pgx has PostgreSQL prepare
// it ahead of the batch, so without the statement timeout. A deadline just past
// the limit covers that and the wait for a connection. Reaching it closes the
// connection, and pgx asks PostgreSQL to cancel what is still running there.
func ReadWithin[T any](ctx context.Context, pool *pgxpool.Pool, limit time.Duration, read func(pgx.Rows, error) (T, error), sql string, args ...any) (T, error) {
	bounded, cancel := context.WithTimeout(ctx, limit+answerGrace)
	defer cancel()
	batch := &pgx.Batch{}
	batch.Queue(`SELECT set_config('statement_timeout', $1, true)`, milliseconds(limit))
	batch.Queue(sql, args...)
	results := pool.SendBatch(bounded, batch)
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
		if ctx.Err() == nil && (SQLState(err) == "57014" || bounded.Err() != nil) {
			return zero, ErrTimeout
		}
		return zero, err
	}
	return out, nil
}
