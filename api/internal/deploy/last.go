package deploy

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LastSucceeded returns when the newest successful static build finished, or
// nil when none has. Deploys that built nothing, such as server-mode
// publishes, are skipped. The deploys_static_built index answers it.
func LastSucceeded(ctx context.Context, pool *pgxpool.Pool) (*time.Time, error) {
	var at *time.Time
	err := pool.QueryRow(ctx, `SELECT max(finished_at) FROM deploys WHERE status = 'succeeded' AND static_build`).Scan(&at)
	return at, err
}
