package metrics

import (
	"context"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type Instruments struct {
	mail metric.Int64Counter
}

func New(provider metric.MeterProvider) (*Instruments, error) {
	if provider == nil {
		return nil, nil
	}
	m := &Instruments{}
	var err error
	m.mail, err = provider.Meter("gocms/api/internal/metrics").Int64Counter("cms.mail.messages", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("mail counter: %w", err)
	}
	return m, nil
}

func (m *Instruments) Mail(ctx context.Context, result string) {
	if m != nil {
		m.mail.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
}
