package sitecache

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func postBeacon(t *testing.T, app *fiber.App, body string, headers map[string]string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, notFoundBeaconPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("POST beacon: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestNotFoundBeaconRecordsPath(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("beacon reached the renderer: %s %s", r.Method, r.URL.Path)
	})
	app, notFound := newTestDoor(t, origin, nil, nil)

	status := postBeacon(t, app, `{"path":"/old-post/","referrer":"https://news.example/item?id=1"}`,
		map[string]string{"User-Agent": "Googlebot/2.1"})
	if status != http.StatusNoContent {
		t.Fatalf("beacon status = %d, want 204", status)
	}
	if len(notFound.hits) != 1 {
		t.Fatalf("recorded hits = %v, want one", notFound.hits)
	}
	hit := notFound.hits[0]
	if hit.Path != "/old-post/" || hit.Referrer != "https://news.example/item?id=1" || !hit.Bot {
		t.Fatalf("recorded hit = %+v, want the beacon's path and referrer, marked as a bot", hit)
	}
}

func TestNotFoundBeaconRejectsBadInput(t *testing.T) {
	app, notFound := newTestDoor(t, http.NotFoundHandler(), nil, nil)
	for name, body := range map[string]string{
		"not json":      "/old-post/",
		"relative path": `{"path":"old-post"}`,
		"control char":  `{"path":"/a\u0007b"}`,
		"too large":     `{"path":"/x","referrer":"` + strings.Repeat("a", notFoundBeaconMaxBody) + `"}`,
	} {
		if status := postBeacon(t, app, body, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, status)
		}
	}
	if len(notFound.hits) != 0 {
		t.Fatalf("recorded hits = %v, want none", notFound.hits)
	}
}

func TestNotFoundBeaconRateLimitsOneClient(t *testing.T) {
	app, notFound := newTestDoor(t, http.NotFoundHandler(), nil, nil)
	for i := range notFoundBeaconRate {
		if status := postBeacon(t, app, `{"path":"/p`+string(rune('a'+i))+`"}`, nil); status != http.StatusNoContent {
			t.Fatalf("beacon %d status = %d, want 204", i, status)
		}
	}
	if status := postBeacon(t, app, `{"path":"/one-too-many"}`, nil); status != http.StatusTooManyRequests {
		t.Fatalf("beacon over the limit status = %d, want 429", status)
	}
	if notFound.recorded("/one-too-many") {
		t.Fatal("a rate-limited beacon was recorded")
	}
}

func TestNotFoundBeaconOffWithPublicAPI(t *testing.T) {
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), NotFound: notFound, PublicAPIOff: true, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if status := postBeacon(t, app, `{"path":"/old-post/"}`, nil); status != http.StatusNotFound {
		t.Fatalf("beacon status with the public API off = %d, want 404", status)
	}
	if len(notFound.hits) != 0 {
		t.Fatalf("recorded hits = %v, want none", notFound.hits)
	}
}
