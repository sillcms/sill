package sitecache

import (
	"bytes"
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"gocms/api/internal/botauth"
	"gocms/api/internal/logging"
)

var requestMetricStatuses = [...]string{"hit", "miss", "bypass", "stale"}
var requestMetricLanes = [...]string{"pages", "queries", "searches"}

type frontDoorMetrics struct {
	renderDuration metric.Float64Histogram
	requestCounts  [len(requestMetricStatuses) * len(requestMetricLanes)]atomic.Int64
	requestIndexes map[requestMetricLabels]int
	observeOptions []metric.ObserveOption
}

type requestMetricLabels struct {
	status string
	lane   string
}

func newFrontDoorMetrics(provider metric.MeterProvider) (*frontDoorMetrics, error) {
	if provider == nil {
		return nil, nil
	}
	meter := provider.Meter("gocms/api/internal/sitecache")
	m := &frontDoorMetrics{
		requestIndexes: make(map[requestMetricLabels]int, len(requestMetricStatuses)*len(requestMetricLanes)),
	}
	for _, status := range requestMetricStatuses {
		for _, lane := range requestMetricLanes {
			index := len(m.observeOptions)
			attributes := attribute.NewSet(
				attribute.String("cache_status", status),
				attribute.String("lane", lane),
			)
			m.requestIndexes[requestMetricLabels{status: status, lane: lane}] = index
			m.observeOptions = append(m.observeOptions, metric.WithAttributeSet(attributes))
		}
	}
	if _, err := meter.Int64ObservableCounter("cms.frontdoor.requests",
		metric.WithDescription("Front-door requests by cache status and cache lane"),
		metric.WithUnit("{request}"),
		metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
			for index := range m.requestCounts {
				count := m.requestCounts[index].Load()
				if count != 0 {
					observer.Observe(count, m.observeOptions[index])
				}
			}
			return nil
		})); err != nil {
		return nil, fmt.Errorf("front-door request counter: %w", err)
	}
	renderDuration, err := meter.Float64Histogram("cms.frontdoor.render.duration",
		metric.WithDescription("Origin render time"),
		metric.WithUnit("ms"))
	if err != nil {
		return nil, fmt.Errorf("front-door render duration histogram: %w", err)
	}
	m.renderDuration = renderDuration
	return m, nil
}

func (m *frontDoorMetrics) middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		lane := frontDoorLane(c.Request().URI().PathOriginal())
		err := c.Next()
		status := logging.CacheStatus(c)
		if lane != "" && status != "" {
			m.recordRequest(status, lane)
		}
		return err
	}
}

func (m *frontDoorMetrics) recordRequest(status, lane string) {
	index, ok := m.requestIndexes[requestMetricLabels{status: status, lane: lane}]
	if ok {
		m.requestCounts[index].Add(1)
	}
}

func (m *frontDoorMetrics) recordRender(ctx context.Context, elapsed time.Duration) {
	m.renderDuration.Record(ctx, float64(elapsed)/float64(time.Millisecond))
}

// frontDoorLane takes the raw path bytes because c.Path() copies the path on
// every request when the app is Immutable.
func frontDoorLane(path []byte) string {
	switch string(path) {
	case publicAPISearchPath:
		return "searches"
	case publicAPIPrefix, "/_image/":
		return "queries"
	case botauth.DirectoryPath, "/readyz":
		return ""
	}
	if bytes.HasPrefix(path, []byte(publicAPIPrefix+"/")) {
		return "queries"
	}
	if bytes.HasPrefix(path, []byte("/media/")) {
		return ""
	}
	return "pages"
}
