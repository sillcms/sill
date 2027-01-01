package sitecache

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.yaml.in/yaml/v3"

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

// usedMetrics returns the metric names in a PromQL expression: what is left
// without strings, label lists, functions, keywords and Grafana variables.
func usedMetrics(expr string) []string {
	for _, notMetric := range []string{
		`"[^"]*"`, `\{[^}]*\}`, `\[[^\]]*\]`, `\$\w+`,
		`\b(by|on|ignoring|without|group_left|group_right)\s*\([^)]*\)`,
		`\b\w+\s*\(`, `\b(and|or|unless|offset|bool)\b`, `\b[\d.]+\w*`,
	} {
		expr = regexp.MustCompile(notMetric).ReplaceAllString(expr, " ")
	}
	return regexp.MustCompile(`[a-zA-Z_:][\w:]*`).FindAllString(expr, -1)
}

func dashboardQueries(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile("../../../docs/guides/monitoring/grafana-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Panels []struct {
			Targets []struct{ Expr string }
		}
		Templating struct {
			List []struct {
				Definition string
				Query      json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(content, &dashboard); err != nil {
		t.Fatal(err)
	}
	var queries []string
	for _, panel := range dashboard.Panels {
		for _, target := range panel.Targets {
			queries = append(queries, target.Expr)
		}
	}
	for _, variable := range dashboard.Templating.List {
		if variable.Definition == "" {
			continue
		}
		var query struct{ Query string }
		if err := json.Unmarshal(variable.Query, &query); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{variable.Definition, query.Query} {
			name, _, _ := strings.Cut(strings.TrimPrefix(text, "label_values("), ",")
			queries = append(queries, name)
		}
	}
	return queries
}

func alertQueries(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile("../../../docs/guides/monitoring/alerts.yml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Groups []struct {
			Rules []struct{ Expr string }
		}
	}
	if err := yaml.Unmarshal(content, &file); err != nil {
		t.Fatal(err)
	}
	var queries []string
	for _, group := range file.Groups {
		for _, rule := range group.Rules {
			queries = append(queries, rule.Expr)
		}
	}
	return queries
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

	for file, queries := range map[string][]string{"grafana-dashboard.json": dashboardQueries(t), "alerts.yml": alertQueries(t)} {
		if len(queries) < 7 {
			t.Errorf("%s: found only %d queries", file, len(queries))
		}
		for _, query := range queries {
			used := usedMetrics(query)
			if len(used) == 0 {
				t.Errorf("%s: no metric found in %s", file, query)
			}
			for _, name := range used {
				if !exported[name] {
					t.Errorf("%s uses %s, which the server doesn't export", file, name)
				}
			}
		}
	}
}
