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

// JobMiddleware measures each run of a job.
func (m *Instruments) JobMiddleware() []rivertype.Middleware {
	if m == nil {
		return nil
	}
	return []rivertype.Middleware{&jobMiddleware{instruments: m}}
}

func (m *jobMiddleware) Work(ctx context.Context, job *rivertype.JobRow, next func(context.Context) error) error {
	start := time.Now()
	// It stays "failed" when the worker panics: River recovers further out.
	result := "failed"
	defer func() {
		if set := m.instruments.current(); set != nil {
			set.jobs.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("kind", job.Kind), attribute.String("result", result)))
		}
	}()
	err := next(ctx)
	var snooze *river.JobSnoozeError
	switch {
	case err == nil:
		result = "succeeded"
	case errors.As(err, &snooze):
		result = "snoozed"
	}
	return err
}
