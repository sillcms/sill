package logging

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestFailedExportIsLoggedInFixedWordsAndNotSentAgain(t *testing.T) {
	for _, signal := range []string{"LOGS", "METRICS"} {
		t.Run(signal, func(t *testing.T) {
			var requests atomic.Int32
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("answer-body-secret"))
			}))
			defer collector.Close()
			t.Setenv("LOG_FORMAT", "json")
			t.Setenv("LOG_LEVEL", "")
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_"+signal+"_ENDPOINT", collector.URL+"/hidden-path")
			t.Setenv("OTEL_BLRP_SCHEDULE_DELAY", "10")
			stdout := &lockedBuffer{}
			shutdown, _, err := setup(Config{}, stdout)
			if err != nil {
				t.Fatal(err)
			}
			if signal == "METRICS" {
				counter, err := otel.GetMeterProvider().Meter("export-errors").Int64Counter("export.errors")
				if err != nil {
					t.Fatal(err)
				}
				counter.Add(t.Context(), 1)
			} else {
				slog.Info("one ordinary log")
				for deadline := time.Now().Add(5 * time.Second); requests.Load() == 0 && time.Now().Before(deadline); {
					time.Sleep(5 * time.Millisecond)
				}
				// Thirty times the export interval: a repeated export would show.
				time.Sleep(300 * time.Millisecond)
			}
			shutdownErr := shutdown(context.Background())
			if got := requests.Load(); got != 1 {
				t.Errorf("the service got %d requests, want 1", got)
			}
			seen := stdout.String()
			if shutdownErr != nil {
				seen += shutdownErr.Error()
			}
			for _, secret := range []string{"answer-body-secret", "hidden-path"} {
				if strings.Contains(seen, secret) {
					t.Errorf("%q is in the server log: %s", secret, seen)
				}
			}
			if !strings.Contains(seen, "key_refused") {
				t.Errorf("the server log does not name the failure: %s", seen)
			}
		})
	}
}
