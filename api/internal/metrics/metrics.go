package metrics

import "go.opentelemetry.io/otel/metric"

type Instruments struct{}

func New(provider metric.MeterProvider) (*Instruments, error) {
	if provider == nil {
		return nil, nil
	}
	return &Instruments{}, nil
}
