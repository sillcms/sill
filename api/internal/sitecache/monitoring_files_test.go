package sitecache

import (
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/metrics"
	"gocms/api/internal/testdb"
)

// prometheusNames returns the names under which Prometheus stores the exported
// metrics, by the rules of OpenTelemetry's Prometheus compatibility page.
func prometheusNames(data metricdata.ResourceMetrics) map[string]bool {
	units := map[string]string{"s": "_seconds", "ms": "_milliseconds"}
	names := map[string]bool{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			name := strings.ReplaceAll(m.Name, ".", "_") + units[m.Unit]
			switch d := m.Data.(type) {
			case metricdata.Histogram[float64]:
				names[name+"_bucket"], names[name+"_count"], names[name+"_sum"] = true, true, true
			case metricdata.Sum[int64]:
				if d.IsMonotonic {
					name += "_total"
				}
				names[name] = true
			default:
				names[name] = true
			}
		}
	}
	return names
}

func TestTheDashboardAndAlertsUseOnlyExportedMetrics(t *testing.T) {
	pool := testdb.Open(t)
	reader, provider := newMetricsProvider(t)
	server, err := metrics.New(provider)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.ObserveJobs(pool); err != nil {
		t.Fatal(err)
	}
	if err := server.ObservePool(pool); err != nil {
		t.Fatal(err)
	}
	front, err := newFrontDoorMetrics(provider, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	front.recordRequest("hit", "pages")
	front.recordRender(t.Context(), time.Millisecond)
	app := fiber.New()
	app.Use(server.HTTP())
	resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	exported := prometheusNames(collectMetrics(t, reader))
	// Recorded only by a running job queue; internal/metrics tests its name.
	exported["cms_jobs_duration_seconds_count"] = true

	metric := regexp.MustCompile(`\b(?:cms|http|db)_[a-z_]+\{|\b(?:cms|http|db)_[a-z_]+\[|\bdb_client_connection_limit\b`)
	for _, file := range []string{"grafana-dashboard.json", "alerts.yml"} {
		content, err := os.ReadFile("../../../docs/guides/monitoring/" + file)
		if err != nil {
			t.Fatal(err)
		}
		used := metric.FindAllString(string(content), -1)
		if len(used) < 5 {
			t.Errorf("%s: found only %d metrics", file, len(used))
		}
		for _, name := range used {
			if name = strings.TrimRight(name, "{["); !exported[name] {
				t.Errorf("%s uses %s, which the server doesn't export", file, name)
			}
		}
	}
}
