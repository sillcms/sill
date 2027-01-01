package metrics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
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
	var discarded int64
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "cms.jobs.discarded" {
				discarded = m.Data.(metricdata.Sum[int64]).DataPoints[0].Value
			}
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
	if discarded != 2 {
		t.Errorf("discarded = %d, want 2: the failed and the panicked job", discarded)
	}
}

func TestOnlyAJobWithoutFurtherTriesIsDiscarded(t *testing.T) {
	failed := errors.New("worker failed")
	stopped, stop := context.WithCancel(t.Context())
	stop()
	late, done := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer done()
	for name, tc := range map[string]struct {
		ctx     context.Context
		attempt int
		err     error
		want    int64
	}{
		"first of two tries": {t.Context(), 1, failed, 0},
		"last try":           {t.Context(), 2, failed, 1},
		"last try timed out": {late, 2, context.DeadlineExceeded, 1},
		"server stops":       {stopped, 2, context.Canceled, 0},
		"cancelled":          {t.Context(), 2, river.JobCancel(failed), 0},
		"snoozed":            {t.Context(), 2, river.JobSnooze(time.Hour), 0},
	} {
		t.Run(name, func(t *testing.T) {
			instruments, reader := metricReader(t)
			middleware := instruments.JobMiddleware()[0].(rivertype.WorkerMiddleware)
			job := &rivertype.JobRow{Kind: "metric_test", Attempt: tc.attempt, MaxAttempts: 2}
			if err := middleware.Work(tc.ctx, job, func(context.Context) error { return tc.err }); !errors.Is(err, tc.err) {
				t.Fatalf("Work = %v, want %v", err, tc.err)
			}
			var data metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &data); err != nil {
				t.Fatal(err)
			}
			for _, scope := range data.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name == "cms.jobs.discarded" {
						if got := m.Data.(metricdata.Sum[int64]).DataPoints[0].Value; got != tc.want {
							t.Errorf("discarded = %d, want %d", got, tc.want)
						}
						return
					}
				}
			}
			t.Error("cms.jobs.discarded isn't exported")
		})
	}
}
