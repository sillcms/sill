package httpapi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
)

func requestRecords(t *testing.T, raw string) []map[string]any {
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

func TestAPIAppAppliesRequestLogMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode logging.RequestLog
		want []string
	}{
		{"problems", logging.RequestLogProblems, []string{"/request-log-missing", "/request-log-broken"}},
		{"none", logging.RequestLogNone, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			app := httpapi.New(httpapi.Deps{LogRequests: tc.mode})
			app.Get("/request-log-ok", func(c fiber.Ctx) error { return c.SendString("ok") })
			app.Get("/request-log-broken", func(c fiber.Ctx) error { return errors.New("secret cause") })
			for _, path := range []string{"/request-log-ok", "/request-log-missing", "/request-log-broken"} {
				resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
				if err != nil {
					t.Fatalf("GET %s: %v", path, err)
				}
				_ = resp.Body.Close()
			}

			records := requestRecords(t, logs.String())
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
