package httpapi

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
)

func limitedApp(t *testing.T, l *auth.RateLimiter, trusted ...string) *fiber.App {
	t.Helper()
	var nets []*net.IPNet
	for _, cidr := range trusted {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		nets = append(nets, n)
	}
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	app.Get("/x", limitBy(l, byClient(Deps{TrustedProxies: nets}), "too many x"), func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
	return app
}

func hit(t *testing.T, app *fiber.App, forwardedFor string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func TestLimitByCountsDownThenRefusesWithRetryAfter(t *testing.T) {
	app := limitedApp(t, newRateLimiter(60), "0.0.0.0/32") // app.Test connects from 0.0.0.0
	for i := range 60 {
		resp := hit(t, app, "203.0.113.1")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, resp.StatusCode)
		}
		if got, want := resp.Header.Get("RateLimit-Remaining"), strconv.Itoa(59-i); got != want {
			t.Fatalf("request %d RateLimit-Remaining = %q, want %q", i+1, got, want)
		}
		if resp.Header.Get("RateLimit-Limit") != "60" || resp.Header.Get("RateLimit-Reset") == "" {
			t.Fatalf("request %d headers = %v", i+1, resp.Header)
		}
	}
	resp := hit(t, app, "203.0.113.1")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" ||
		resp.Header.Get("RateLimit-Remaining") != "0" {
		t.Fatalf("61st = %d, headers %v; want 429 with Retry-After and RateLimit-Remaining 0", resp.StatusCode, resp.Header)
	}
	if got := hit(t, app, "203.0.113.2").StatusCode; got != http.StatusOK {
		t.Fatalf("second client = %d, want 200", got)
	}
}

func TestLimitByIgnoresForwardedForFromAnUntrustedClient(t *testing.T) {
	app := limitedApp(t, newRateLimiter(3)) // no trusted proxies
	for i := range 3 {
		if got := hit(t, app, "198.51.100."+strconv.Itoa(i+1)).StatusCode; got != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, got)
		}
	}
	if got := hit(t, app, "198.51.100.99").StatusCode; got != http.StatusTooManyRequests {
		t.Fatalf("request with a fresh spoofed address = %d, want 429 from the shared bucket", got)
	}
}

func TestLimitByZeroTurnsTheLimitOff(t *testing.T) {
	app := limitedApp(t, newRateLimiter(0))
	for i := range 200 {
		resp := hit(t, app, "")
		if resp.StatusCode != http.StatusOK || resp.Header.Get("RateLimit-Limit") != "" {
			t.Fatalf("request %d = %d headers %v, want 200 without limit headers", i+1, resp.StatusCode, resp.Header)
		}
	}
}

// The editor autosaves 2 seconds after the last change (AUTOSAVE_DELAY in
// admin/src/autosave.ts), so five minutes of steady typing is 150 saves.
func TestDefaultEntrySaveLimitHoldsForFiveMinutesOfAutosaves(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ENTRY_SAVE_RATE", "")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newRateLimiter(cfg.EntrySaveRate)
	l.Now = func() time.Time { return now }
	for i := range 150 {
		if d := l.Decide("editor"); !d.Allowed {
			t.Fatalf("autosave %d at %s was refused", i+1, now.Format("15:04:05"))
		}
		now = now.Add(2 * time.Second)
	}
}

func TestLimitByResetHeadersFollowTheClockAndReplenishAtExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newRateLimiter(2)
	l.Now = func() time.Time { return now }
	app := limitedApp(t, l)

	if r := hit(t, app, ""); r.StatusCode != http.StatusOK || r.Header.Get("RateLimit-Reset") != "60" {
		t.Fatalf("first = %d reset %q, want 200 and 60", r.StatusCode, r.Header.Get("RateLimit-Reset"))
	}
	now = now.Add(20 * time.Second)
	if r := hit(t, app, ""); r.StatusCode != http.StatusOK || r.Header.Get("RateLimit-Reset") != "40" || r.Header.Get("RateLimit-Remaining") != "0" {
		t.Fatalf("second = %d reset %q remaining %q, want 200, 40 and 0", r.StatusCode, r.Header.Get("RateLimit-Reset"), r.Header.Get("RateLimit-Remaining"))
	}
	now = now.Add(10 * time.Second)
	r := hit(t, app, "")
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") != "30" || r.Header.Get("RateLimit-Reset") != "30" {
		t.Fatalf("refusal = %d Retry-After %q RateLimit-Reset %q, want 429, 30 and 30", r.StatusCode, r.Header.Get("Retry-After"), r.Header.Get("RateLimit-Reset"))
	}
	now = now.Add(30 * time.Second) // the window ends exactly now
	if r := hit(t, app, ""); r.StatusCode != http.StatusOK || r.Header.Get("RateLimit-Remaining") != "1" || r.Header.Get("RateLimit-Reset") != "60" {
		t.Fatalf("first at reset = %d remaining %q reset %q, want 200, 1 and 60", r.StatusCode, r.Header.Get("RateLimit-Remaining"), r.Header.Get("RateLimit-Reset"))
	}
}
