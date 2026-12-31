package metrics

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"time"
)

const jobCountsQuery = `SELECT CASE
 WHEN state IN ('available', 'scheduled', 'pending') THEN 'waiting'
 WHEN state = 'retryable' THEN 'retrying'
 ELSE state::text END AS state, count(*)
 FROM river_job
 WHERE state IN ('available', 'running', 'retryable', 'discarded', 'scheduled', 'pending')
 AND (state NOT IN ('scheduled', 'pending') OR scheduled_at <= now())
 GROUP BY 1`

func (m *Instruments) ObserveJobs(pool *pgxpool.Pool) error {
	if m == nil {
		return nil
	}
	_, err := m.meter.Int64ObservableGauge("cms.jobs.count", metric.WithUnit("{job}"), metric.WithInt64Callback(func(ctx context.Context, observer metric.Int64Observer) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rows, err := pool.Query(ctx, jobCountsQuery)
		if err != nil {
			return nil
		}
		defer rows.Close()
		counts := map[string]int64{"waiting": 0, "running": 0, "retrying": 0, "discarded": 0}
		for rows.Next() {
			var state string
			var count int64
			if err := rows.Scan(&state, &count); err != nil {
				return nil
			}
			counts[state] = count
		}
		if rows.Err() != nil {
			return nil
		}
		for state, count := range counts {
			observer.Observe(count, metric.WithAttributes(attribute.String("state", state)))
		}
		return nil
	}))
	if err != nil {
		return fmt.Errorf("job count gauge: %w", err)
	}
	return nil
}
