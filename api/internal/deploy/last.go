package deploy

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LastSucceeded returns when the newest successful deploy finished, or nil
// when none has.
func LastSucceeded(ctx context.Context, pool *pgxpool.Pool) (*time.Time, error) {
	var at *time.Time
	err := pool.QueryRow(ctx, `SELECT max(finished_at) FROM deploys WHERE status = 'succeeded'`).Scan(&at)
	return at, err
}
