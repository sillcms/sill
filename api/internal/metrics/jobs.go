package metrics

import (
	"context"
	"errors"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type jobMiddleware struct {
	river.MiddlewareDefaults
	instruments *Instruments
}

func (m *Instruments) JobMiddleware() []rivertype.Middleware {
	if m == nil {
		return nil
	}
	return []rivertype.Middleware{&jobMiddleware{instruments: m}}
}

func (m *jobMiddleware) Work(ctx context.Context, job *rivertype.JobRow, next func(context.Context) error) error {
	start := time.Now()
	err := next(ctx)
	result := "succeeded"
	var snooze *river.JobSnoozeError
	switch {
	case errors.As(err, &snooze):
		result = "snoozed"
	case err != nil:
		result = "failed"
	}
	m.instruments.jobs.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("kind", job.Kind), attribute.String("result", result)))
	return err
}
