package sitecache

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"gocms/api/internal/botauth"
	"gocms/api/internal/logging"
)

// Positions in requestMetricStatuses.
const (
	statusHit = iota
	statusMiss
	statusBypass
	statusStale
)

var requestMetricStatuses = [...]string{statusHit: "hit", statusMiss: "miss", statusBypass: "bypass", statusStale: "stale"}
var requestMetricLanes = [...]string{"pages", "queries", "searches"}

type frontDoorMetrics struct {
	counts *requestCounts
	// renderDuration is nil without a meter provider.
	renderDuration metric.Float64Histogram
}

// newFrontDoorMetrics counts requests in counter and reports them to provider.
// Either may be nil; with neither it returns nil.
func newFrontDoorMetrics(provider metric.MeterProvider, counter *HitCounter) (*frontDoorMetrics, error) {
	if provider == nil && counter == nil {
		return nil, nil
	}
	m := &frontDoorMetrics{counts: &requestCounts{}}
	if counter != nil {
		m.counts = &counter.counts
	}
	if provider == nil {
		return m, nil
	}
	var observeOptions [len(requestMetricLanes)][len(requestMetricStatuses)]metric.ObserveOption
	for lane := range observeOptions {
		for status := range observeOptions[lane] {
			observeOptions[lane][status] = metric.WithAttributeSet(attribute.NewSet(
				attribute.String("cache_status", requestMetricStatuses[status]),
				attribute.String("lane", requestMetricLanes[lane]),
			))
		}
	}
	meter := provider.Meter("gocms/api/internal/sitecache")
	if _, err := meter.Int64ObservableCounter("cms.frontdoor.requests",
		metric.WithDescription("Front-door requests by cache status and cache lane"),
		metric.WithUnit("{request}"),
		metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
			for lane, counts := range m.counts.load() {
				for status, count := range counts {
					if count != 0 {
						observer.Observe(count, observeOptions[lane][status])
					}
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
		lane := frontDoorLane(c.Path())
		err := c.Next()
		status := logging.CacheStatus(c)
		if lane != "" && status != "" {
			m.recordRequest(status, lane)
		}
		return err
	}
}

func (m *frontDoorMetrics) recordRequest(status, lane string) {
	l, s := slices.Index(requestMetricLanes[:], lane), slices.Index(requestMetricStatuses[:], status)
	if l >= 0 && s >= 0 {
		m.counts[l][s].Add(1)
	}
}

func (m *frontDoorMetrics) recordRender(ctx context.Context, elapsed time.Duration) {
	m.renderDuration.Record(ctx, float64(elapsed)/float64(time.Millisecond))
}

// frontDoorLane takes the path the front door routes on, c.Path(), so every
// spelling of an address is in the same group.
func frontDoorLane(path string) string {
	switch path {
	case publicAPISearchPath:
		return "searches"
	case "/_image/":
		return "queries"
	case botauth.DirectoryPath, "/readyz":
		return ""
	}
	// Fiber ignores case when it matches the API and media routes.
	folded := strings.ToLower(path)
	if folded == publicAPIPrefix || strings.HasPrefix(folded, publicAPIPrefix+"/") {
		return "queries"
	}
	if strings.HasPrefix(folded, "/media/") {
		return ""
	}
	return "pages"
}
