package metrics_test

import (
	"bytes"
	"log/slog"
	"reflect"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/testdb"
)

func queueCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "cms.jobs.count" {
				continue
			}
			for _, point := range m.Data.(metricdata.Gauge[int64]).DataPoints {
				state, _ := point.Attributes.Value("state")
				want := attribute.NewSet(attribute.String("state", state.AsString()))
				if !point.Attributes.Equals(&want) {
					t.Errorf("labels = %v", point.Attributes)
				}
				counts[state.AsString()] = point.Value
			}
		}
	}
	return counts
}

func TestJobCounts(t *testing.T) {
	pool := testdb.Open(t)
	instruments, reader := metricReader(t)
	if err := instruments.ObserveJobs(pool); err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"waiting": 0, "running": 0, "retrying": 0, "discarded": 0}
	if got := queueCounts(t, reader); !reflect.DeepEqual(got, want) {
		t.Fatalf("empty = %v, want %v", got, want)
	}
	for _, state := range []string{"available", "running", "retryable", "discarded", "scheduled", "pending", "completed", "cancelled"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO river_job (state, kind, args, max_attempts, scheduled_at, finalized_at) VALUES ($1, 'metric_test', '{}', 1, now() - interval '1 hour', CASE WHEN $1::river_job_state IN ('completed','cancelled','discarded') THEN now() ELSE NULL END)`, state); err != nil {
			t.Fatal(err)
		}
	}
	for _, state := range []string{"scheduled", "pending"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO river_job (state, kind, args, max_attempts, scheduled_at) VALUES ($1, 'metric_test', '{}', 1, now() + interval '1 hour')`, state); err != nil {
			t.Fatal(err)
		}
	}
	want = map[string]int64{"waiting": 3, "running": 1, "retrying": 1, "discarded": 1}
	if got := queueCounts(t, reader); !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %v, want %v", got, want)
	}
	pool.Close()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	instruments.Mail(t.Context(), "sent")
	if got := queueCounts(t, reader); len(got) != 0 {
		t.Fatalf("closed pool reports %v", got)
	}
	if logs.Len() != 0 {
		t.Errorf("a pool closed by a normal stop logs %s", logs.String())
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "cms.mail.messages" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if point.Value == 1 {
					return
				}
			}
		}
	}
	t.Fatal("failed query stopped mail collection")
}

func TestPoolMetrics(t *testing.T) {
	pool := testdb.Open(t)
	instruments, reader := metricReader(t)
	if err := instruments.ObservePool(pool); err != nil {
		t.Fatal(err)
	}
	connection, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Release()
	before := pool.Stat()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "db.client.connection.count" && m.Name != "db.client.connection.limit" {
				continue
			}
			if m.Unit != "{connection}" {
				t.Errorf("unit = %q", m.Unit)
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				labels := []attribute.KeyValue{attribute.String("db.client.connection.pool.name", "cms")}
				key := "limit"
				if m.Name == "db.client.connection.count" {
					state, _ := point.Attributes.Value("db.client.connection.state")
					key = state.AsString()
					labels = append(labels, attribute.String("db.client.connection.state", key))
				}
				want := attribute.NewSet(labels...)
				if !point.Attributes.Equals(&want) {
					t.Errorf("labels = %v, want %v", point.Attributes, want)
				}
				counts[key] = point.Value
			}
		}
	}
	want := map[string]int64{"used": 1, "idle": int64(before.IdleConns()), "limit": int64(before.MaxConns())}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("pool = %v, want %v", counts, want)
	}
	if after := pool.Stat().AcquireCount(); after != before.AcquireCount() {
		t.Errorf("collection acquired a connection: %d -> %d", before.AcquireCount(), after)
	}
}
