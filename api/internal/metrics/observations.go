package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/puddle/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.37.0"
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobsPool = pool
	if set := m.state.Load(); set != nil {
		return set.observeJobs(pool)
	}
	return nil
}

func (m *instrumentSet) observeJobs(pool *pgxpool.Pool) error {
	_, err := m.meter.Int64ObservableGauge("cms.jobs.count", metric.WithUnit("{job}"), metric.WithInt64Callback(func(ctx context.Context, observer metric.Int64Observer) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		counts := map[string]int64{"waiting": 0, "running": 0, "retrying": 0, "discarded": 0}
		var state string
		var count int64
		rows, _ := pool.Query(ctx, jobCountsQuery) // ForEachRow returns the query's error.
		_, err := pgx.ForEachRow(rows, []any{&state, &count}, func() error {
			counts[state] = count
			return nil
		})
		// A normal stop closes the pool before the last export.
		if errors.Is(err, puddle.ErrClosedPool) {
			return nil
		}
		if err != nil {
			slog.WarnContext(ctx, "job counts unavailable", "event", "metrics.job_count_failed", "err", err)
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

func (m *Instruments) ObservePool(pool *pgxpool.Pool) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pool = pool
	if set := m.state.Load(); set != nil {
		return set.observePool(pool)
	}
	return nil
}

func (m *instrumentSet) observePool(pool *pgxpool.Pool) error {
	count, err := m.meter.Int64ObservableUpDownCounter("db.client.connection.count", metric.WithUnit("{connection}"))
	if err != nil {
		return fmt.Errorf("pool connection count: %w", err)
	}
	limit, err := m.meter.Int64ObservableUpDownCounter("db.client.connection.limit", metric.WithUnit("{connection}"))
	if err != nil {
		return fmt.Errorf("pool connection limit: %w", err)
	}
	_, err = m.meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		stat := pool.Stat()
		name := semconv.DBClientConnectionPoolName("cms")
		observer.ObserveInt64(count, int64(stat.IdleConns()), metric.WithAttributes(name, semconv.DBClientConnectionStateIdle))
		observer.ObserveInt64(count, int64(stat.AcquiredConns()), metric.WithAttributes(name, semconv.DBClientConnectionStateUsed))
		observer.ObserveInt64(limit, int64(stat.MaxConns()), metric.WithAttributes(name))
		return nil
	}, count, limit)
	if err != nil {
		return fmt.Errorf("pool observations: %w", err)
	}
	return nil
}
