package sitecache_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3/middleware/adaptor"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

func postOAuthToken(t *testing.T, app http.Handler, visitor string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if visitor != "" {
		req.Header.Set("X-Forwarded-For", visitor)
	}
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, req)
	return recorder.Code
}

func TestOAuthFrontDoorRateLimitIsPerVisitor(t *testing.T) {
	api := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example"})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:            "http://renderer.invalid",
		APIOrigin:         "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api),
		Cache:             sitecache.NewMemoryStore(1 << 20),
		Timeout:           time.Second,
		TrustedProxies:    []string{"192.0.2.1/32"}, // httptest requests arrive from 192.0.2.1.
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	doorHandler := adaptor.FiberApp(door)

	for i := range 30 {
		if status := postOAuthToken(t, doorHandler, "198.51.100.10"); status != http.StatusBadRequest {
			t.Fatalf("visitor A request %d status = %d, want 400", i+1, status)
		}
	}
	if status := postOAuthToken(t, doorHandler, "198.51.100.11"); status != http.StatusBadRequest {
		t.Fatalf("visitor B after visitor A's burst status = %d, want 400", status)
	}
	if status := postOAuthToken(t, doorHandler, "198.51.100.10"); status != http.StatusTooManyRequests {
		t.Fatalf("visitor A's 31st request status = %d, want 429", status)
	}
}
