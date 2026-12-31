package metrics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/metrics"
	"gocms/api/internal/testdb"
)

type metricArgs struct {
	Result string `json:"result"`
}

func (metricArgs) Kind() string { return "metric_test" }

type metricWorker struct {
	river.WorkerDefaults[metricArgs]
}

func (*metricWorker) Work(_ context.Context, job *river.Job[metricArgs]) error {
	switch job.Args.Result {
	case "failed":
		return errors.New("worker failed")
	case "snoozed":
		return river.JobSnooze(time.Hour)
	case "cancelled":
		return river.JobCancel(errors.New("cancelled"))
	case "panicked":
		panic("worker crashed")
	default:
		return nil
	}
}

func metricReader(t *testing.T) (*metrics.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	instruments, err := metrics.New(provider)
	if err != nil {
		t.Fatal(err)
	}
	return instruments, reader
}

func TestJobDuration(t *testing.T) {
	pool := testdb.Open(t)
	instruments, reader := metricReader(t)
	workers := river.NewWorkers()
	river.AddWorker(workers, &metricWorker{})
	client, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Workers: workers, Queues: map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 1}},
		Middleware: instruments.JobMiddleware(),
	})
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := client.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed, river.EventKindJobSnoozed, river.EventKindJobCancelled)
	defer unsubscribe()
	if err := client.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.Stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	for _, result := range []string{"succeeded", "failed", "snoozed", "cancelled", "panicked"} {
		if _, err := client.Insert(t.Context(), metricArgs{Result: result}, &river.InsertOpts{MaxAttempts: 1}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-events:
		case <-time.After(10 * time.Second):
			t.Fatal("worker did not finish")
		}
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]uint64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "cms.jobs.duration" {
				continue
			}
			if m.Unit != "s" {
				t.Errorf("unit = %q", m.Unit)
			}
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if len(point.Bounds) == 0 || point.Bounds[0] != .01 {
					t.Errorf("bounds = %v, want the first at 10 ms", point.Bounds)
				}
				result, _ := point.Attributes.Value("result")
				want := attribute.NewSet(attribute.String("result", result.AsString()), attribute.String("kind", "metric_test"))
				if !point.Attributes.Equals(&want) {
					t.Errorf("labels = %v", point.Attributes)
				}
				counts[result.AsString()] += point.Count
			}
		}
	}
	if len(counts) != 3 || counts["succeeded"] != 1 || counts["failed"] != 3 || counts["snoozed"] != 1 {
		t.Fatalf("counts = %v, want succeeded:1 failed:3 snoozed:1", counts)
	}
}
