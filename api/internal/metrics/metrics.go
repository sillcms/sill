// Package metrics holds the server's OpenTelemetry instruments, except the front
// door's, which are in sitecache. No label may hold a path, an address, an id, a
// name a person gave, or an error text.
package metrics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Instruments always exists. Its instruments
// follow monitoring exporter swaps; with the no-op provider recording is a
// cheap atomic read and a no-op instrument call.
type Instruments struct {
	state    atomic.Pointer[instrumentSet]
	mu       sync.Mutex
	jobsPool *pgxpool.Pool
	pool     *pgxpool.Pool
}

type instrumentSet struct {
	meter     metric.Meter
	mail      metric.Int64Counter
	hook      metric.Int64Counter
	publish   metric.Int64Counter
	http      metric.Float64Histogram
	jobs      metric.Float64Histogram
	discarded metric.Int64Counter
}

func New(provider metric.MeterProvider) (*Instruments, error) {
	if provider == nil {
		provider = noop.NewMeterProvider()
	}
	m := &Instruments{}
	if err := m.Rebind(provider); err != nil {
		return nil, err
	}
	return m, nil
}

// Rebind moves every instrument and registered observation to provider. A nil
// provider means the no-op provider: nothing is collected and no observation
// query runs.
func (m *Instruments) Rebind(provider metric.MeterProvider) error {
	if m == nil {
		return nil
	}
	if provider == nil {
		provider = noop.NewMeterProvider()
	}
	set, err := newInstrumentSet(provider)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobsPool != nil {
		if err := set.observeJobs(m.jobsPool); err != nil {
			return err
		}
	}
	if m.pool != nil {
		if err := set.observePool(m.pool); err != nil {
			return err
		}
	}
	m.state.Store(set)
	return nil
}

func newInstrumentSet(provider metric.MeterProvider) (*instrumentSet, error) {
	m := &instrumentSet{meter: provider.Meter("gocms/api/internal/metrics")}
	var err error
	m.mail, err = m.meter.Int64Counter("cms.mail.messages", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("mail counter: %w", err)
	}
	m.http, err = m.meter.Float64Histogram("http.server.request.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .075, .1, .25, .5, .75, 1, 2.5, 5, 7.5, 10))
	if err != nil {
		return nil, fmt.Errorf("HTTP duration: %w", err)
	}
	m.publish, err = m.meter.Int64Counter("cms.publish.runs", metric.WithUnit("{run}"))
	if err != nil {
		return nil, fmt.Errorf("publish counter: %w", err)
	}
	m.hook, err = m.meter.Int64Counter("cms.publish.hook_deliveries", metric.WithUnit("{delivery}"))
	if err != nil {
		return nil, fmt.Errorf("hook counter: %w", err)
	}
	m.jobs, err = m.meter.Float64Histogram("cms.jobs.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.01, .05, .1, .5, 1, 5, 10, 30, 60, 120, 300, 600))
	if err != nil {
		return nil, fmt.Errorf("job duration: %w", err)
	}
	m.discarded, err = m.meter.Int64Counter("cms.jobs.discarded", metric.WithUnit("{job}"))
	if err != nil {
		return nil, fmt.Errorf("discarded job counter: %w", err)
	}
	// Without a value before it, the first failure is no increase, and an alert
	// on the increase stays silent.
	startAtZero(m.mail, "sent", "refused", "withheld", "failed")
	startAtZero(m.publish, "succeeded", "failed")
	startAtZero(m.hook, "succeeded", "failed")
	m.discarded.Add(context.Background(), 0)
	return m, nil
}

func startAtZero(counter metric.Int64Counter, results ...string) {
	for _, result := range results {
		counter.Add(context.Background(), 0, metric.WithAttributes(attribute.String("result", result)))
	}
}

func (m *Instruments) current() *instrumentSet {
	if m == nil {
		return nil
	}
	return m.state.Load()
}

func (m *Instruments) Mail(ctx context.Context, result string) {
	if set := m.current(); set != nil {
		set.mail.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}

func (m *Instruments) Publish(ctx context.Context, result string) {
	if set := m.current(); set != nil {
		set.publish.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}

func (m *Instruments) Hook(ctx context.Context, result string) {
	if set := m.current(); set != nil {
		set.hook.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}
