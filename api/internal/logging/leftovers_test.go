package logging

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A service that sends bytes after its answer makes net/http write a line
// through the standard log package.
func TestStandardLogIsNotExported(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var requests atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				request, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, request.Body)
				requests.Add(1)
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
				time.Sleep(20 * time.Millisecond)
				_, _ = io.WriteString(conn, "extra bytes")
				time.Sleep(20 * time.Millisecond)
			}()
		}
	}()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "http://"+listener.Addr().String()+"/v1/logs")
	t.Setenv("OTEL_BLRP_SCHEDULE_DELAY", "10")
	stdout := &lockedBuffer{}
	shutdown, _, err := setup(Config{}, stdout)
	if err != nil {
		t.Fatal(err)
	}
	slog.Info("one ordinary log")
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(stdout.String(), "Unsolicited response") && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(stdout.String(), "Unsolicited response") {
		t.Fatal("net/http's line is not on stdout")
	}
	// Many times the export interval: a repeated export would show.
	time.Sleep(300 * time.Millisecond)
	_ = shutdown(context.Background())
	if got := requests.Load(); got != 1 {
		t.Errorf("the service got %d requests, want 1", got)
	}
}

func TestRefusedAddressIsNotInTheSetupError(t *testing.T) {
	for _, signal := range []string{"LOGS", "METRICS"} {
		t.Run(signal, func(t *testing.T) {
			t.Setenv("LOG_FORMAT", "json")
			t.Setenv("LOG_LEVEL", "")
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
			variable := "OTEL_EXPORTER_OTLP_" + signal + "_ENDPOINT"
			t.Setenv(variable, "collector {region}.example/hidden-path")
			_, _, err := setup(Config{}, io.Discard)
			if err == nil {
				t.Fatal("setup accepted the address")
			}
			if strings.Contains(err.Error(), "hidden-path") || !strings.Contains(err.Error(), variable) {
				t.Errorf("error = %q, want the variable's name without the address", err)
			}
		})
	}
}
