package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/testdb"
)

type fakeMonitoring struct {
	status  logging.MonitoringStatus
	result  logging.MonitoringTestResult
	err     error
	calls   atomic.Int32
	entered chan struct{}
	unblock chan struct{}
	// during runs while the status is read or the test log is sent.
	during func()
}

func (f *fakeMonitoring) Status() logging.MonitoringStatus {
	if f.during != nil {
		f.during()
	}
	return f.status
}

func (f *fakeMonitoring) TestLogIf(_ context.Context, current func() bool) (logging.MonitoringTestResult, error) {
	if !current() {
		return logging.MonitoringTestResult{}, logging.ErrMonitoringSwitched
	}
	call := f.calls.Add(1)
	if f.during != nil {
		f.during()
	}
	if f.entered != nil {
		if call > 1 {
			return logging.MonitoringTestResult{}, logging.ErrMonitoringTestRunning
		}
		close(f.entered)
		<-f.unblock
	}
	return f.result, f.err
}

func monitoringStatusFixture() logging.MonitoringStatus {
	accepted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	failed := accepted.Add(-time.Hour)
	return logging.MonitoringStatus{
		Logs: logging.SignalStatus{
			On:             true,
			Host:           "collector.example:4318",
			LastAcceptedAt: &accepted,
			LastFailedAt:   &failed,
			Failure:        "service_error",
		},
		Metrics: logging.SignalStatus{On: false, Host: ""},
	}
}

func TestMonitoringStatusRoute(t *testing.T) {
	monitor := &fakeMonitoring{status: monitoringStatusFixture()}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Monitoring = monitor
	})

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("monitoring status = %d %s, want 200", status, body)
	}
	var answer struct {
		Data logging.MonitoringStatus `json:"data"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	if !reflect.DeepEqual(answer.Data, monitor.status) {
		t.Fatalf("answer = %+v, want %+v", answer.Data, monitor.status)
	}
	if !strings.Contains(string(body), `"last_failed_at":null`) {
		t.Fatalf("metrics last_failed_at is missing instead of null: %s", body)
	}

	editorToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	limitedToken, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{}, auth.NewToken{Name: "limited", Scopes: []string{"integrations:read"}})
	if err != nil {
		t.Fatal(err)
	}
	for who, token := range map[string]string{"editor": editorToken, "token without the scope": limitedToken} {
		for _, methodPath := range [][2]string{{http.MethodGet, "/api/v1/admin/monitoring"}, {http.MethodPost, "/api/v1/admin/monitoring/test"}} {
			status, _ := request(t, app, methodPath[0], methodPath[1], token, "")
			if status != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", who, methodPath[0], methodPath[1], status)
			}
		}
	}
	if monitor.calls.Load() != 0 {
		t.Fatalf("a refused POST called the monitor %d times", monitor.calls.Load())
	}
}

func TestMonitoringTestLogLimit(t *testing.T) {
	monitor := &fakeMonitoring{result: logging.MonitoringTestResult{Accepted: true}}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Monitoring = monitor
	})
	for i := range 10 {
		if status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, ""); status != http.StatusOK {
			t.Fatalf("test log %d = %d %s, want 200", i+1, status, body)
		}
	}
	status, _ := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
	if status != http.StatusTooManyRequests || monitor.calls.Load() != 10 {
		t.Fatalf("test log 11 = %d after %d sent, want 429 after 10", status, monitor.calls.Load())
	}
}

func TestMonitoringTestRouteAnswersAndAudit(t *testing.T) {
	monitor := &fakeMonitoring{result: logging.MonitoringTestResult{Accepted: true, AnsweredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Monitoring = monitor
	})

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("test log = %d %s, want 200", status, body)
	}
	if string(body) != `{"data":{"accepted":true,"answered_at":"2026-01-02T03:04:05Z"}}` {
		t.Fatalf("accepted answer = %s", body)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "monitoring.test_log" || rows[0].ObjectKind != "monitoring" {
		t.Fatalf("audit rows = %+v, want one monitoring.test_log row", rows)
	}

	monitor.result = logging.MonitoringTestResult{Failure: "key_refused", AnsweredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("refused test log = %d %s, want 200", status, body)
	}
	if string(body) != `{"data":{"accepted":false,"failure":"key_refused","answered_at":"2026-01-02T03:04:05Z"}}` {
		t.Fatalf("failure answer = %s", body)
	}
}

func TestMonitoringTestConflicts(t *testing.T) {
	t.Run("switched while version still matches", func(t *testing.T) {
		monitor := &fakeMonitoring{err: logging.ErrMonitoringSwitched}
		app, _ := newApp(t, func(d *httpapi.Deps) {
			d.Monitoring = monitor
		})
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
		if status != http.StatusConflict || !strings.Contains(string(body), "This server doesn't run the connection the page shows. Reload the page, or try again in a minute.") {
			t.Fatalf("switched = %d %s, want the fixed 409", status, body)
		}
	})

	t.Run("logs off", func(t *testing.T) {
		monitor := &fakeMonitoring{err: logging.ErrMonitoringLogsOff}
		app, _ := newApp(t, func(d *httpapi.Deps) {
			d.Monitoring = monitor
		})
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
		if status != http.StatusConflict || !strings.Contains(string(body), "logs are not being sent") {
			t.Fatalf("logs off = %d %s, want the fixed 409", status, body)
		}
	})

	t.Run("test already running", func(t *testing.T) {
		monitor := &fakeMonitoring{
			result:  logging.MonitoringTestResult{Accepted: true},
			entered: make(chan struct{}),
			unblock: make(chan struct{}),
		}
		app, _ := newApp(t, func(d *httpapi.Deps) {
			d.Monitoring = monitor
		})
		first := make(chan int, 1)
		go func() {
			status, _ := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
			first <- status
		}()
		<-monitor.entered
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
		close(monitor.unblock)
		if status != http.StatusConflict || !strings.Contains(string(body), "a test log is already being sent") {
			t.Fatalf("second test = %d %s, want the fixed 409", status, body)
		}
		if got := <-first; got != http.StatusOK {
			t.Fatalf("first test = %d, want 200", got)
		}
	})

	t.Run("nil monitor", func(t *testing.T) {
		app, _ := newApp(t)
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "")
		if status != http.StatusConflict || !strings.Contains(string(body), "logs are not being sent") {
			t.Fatalf("nil monitor = %d %s, want the fixed 409", status, body)
		}
	})
}
