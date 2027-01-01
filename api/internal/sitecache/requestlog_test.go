package sitecache

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gocms/api/internal/logging"
)

func frontDoorRequestRecords(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var records []map[string]any
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	for {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				return records
			}
			t.Fatalf("decode log line: %v in %q", err, raw)
		}
		if record["msg"] == "request" {
			records = append(records, record)
		}
	}
}

func TestFrontDoorAppliesRequestLogMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode logging.RequestLog
		want []string
	}{
		{"problems", logging.RequestLogProblems, []string{"/missing/", "/broken/"}},
		{"none", logging.RequestLogNone, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				switch r.URL.Path {
				case "/ok/":
					_, _ = w.Write([]byte("ok"))
				case "/broken/":
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte("broken"))
				default:
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte("missing"))
				}
			}))
			t.Cleanup(server.Close)
			app, err := NewApp(Config{
				Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{}, NotFound: &fakeNotFound{},
				Timeout: time.Second, LogRequests: tc.mode,
			})
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}

			for _, tc := range []struct {
				path   string
				status int
			}{
				{"/ok/", http.StatusOK},
				{"/missing/", http.StatusNotFound},
				{"/broken/", http.StatusInternalServerError},
			} {
				status, header, _ := request(t, app, http.MethodGet, tc.path, nil)
				if status != tc.status {
					t.Fatalf("GET %s status = %d, want %d", tc.path, status, tc.status)
				}
				if header.Get("X-Request-Id") == "" {
					t.Errorf("GET %s has no request id header", tc.path)
				}
			}

			records := frontDoorRequestRecords(t, logs.String())
			if len(records) != len(tc.want) {
				t.Fatalf("got %d request records, want %d: %q", len(records), len(tc.want), logs.String())
			}
			for i, path := range tc.want {
				if records[i]["path"] != path {
					t.Errorf("record %d path = %v, want %s", i, records[i]["path"], path)
				}
			}
		})
	}
}
