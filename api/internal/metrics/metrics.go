// Package metrics holds the server's OpenTelemetry instruments, except the front
// door's, which are in sitecache. No label may hold a path, an address, an id, a
// name a person gave, or an error text.
package metrics

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Instruments is nil without a metrics endpoint. Every method but HTTP works on nil.
type Instruments struct {
	meter   metric.Meter
	mail    metric.Int64Counter
	hook    metric.Int64Counter
	publish metric.Int64Counter
	http    metric.Float64Histogram
	jobs    metric.Float64Histogram
}

func New(provider metric.MeterProvider) (*Instruments, error) {
	if provider == nil {
		return nil, nil
	}
	m := &Instruments{meter: provider.Meter("gocms/api/internal/metrics")}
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
	return m, nil
}

func (m *Instruments) Mail(ctx context.Context, result string) {
	if m != nil {
		m.mail.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}

func (m *Instruments) Publish(ctx context.Context, result string) {
	if m != nil {
		m.publish.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}

func (m *Instruments) Hook(ctx context.Context, result string) {
	if m != nil {
		m.hook.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}
