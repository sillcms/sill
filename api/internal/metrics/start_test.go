package metrics_test

import (
	"maps"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// An increase needs a value before it: a counter that first appears with its
// first failure shows none.
func TestResultCountersStartAtZero(t *testing.T) {
	_, reader := metricReader(t)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				result, _ := point.Attributes.Value("result")
				got[m.Name+" "+result.AsString()] = point.Value
			}
		}
	}
	want := map[string]int64{
		"cms.publish.runs succeeded": 0, "cms.publish.runs failed": 0,
		"cms.publish.hook_deliveries succeeded": 0, "cms.publish.hook_deliveries failed": 0,
		"cms.jobs.discarded ":    0,
		"cms.mail.messages sent": 0, "cms.mail.messages refused": 0, "cms.mail.messages withheld": 0, "cms.mail.messages failed": 0,
	}
	if !maps.Equal(got, want) {
		t.Errorf("counters before the first event = %v, want %v", got, want)
	}
}
