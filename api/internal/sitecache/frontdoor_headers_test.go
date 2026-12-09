package sitecache

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestInProcessAPITransportStripsForwardingHeaders(t *testing.T) {
	api := fiber.New()
	api.Get("/echo", func(c fiber.Ctx) error {
		var seen []string
		for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-Ip"} {
			if value := c.Get(name); value != "" {
				seen = append(seen, name+": "+value)
			}
		}
		return c.SendString(strings.Join(seen, "\n"))
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://api.invalid/echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Forwarded", "for=203.0.113.9")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Real-Ip", "203.0.113.9")

	resp, err := NewInProcessAPITransport(api).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if len(body) != 0 {
		t.Fatalf("API received forwarding headers:\n%s", body)
	}
}

func TestRendererNeverReceivesSessionCookie(t *testing.T) {
	var leaked atomic.Value
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie := r.Header.Get("Cookie"); cookie != "" {
			leaked.Store(r.Method + " " + cookie)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "page")
	})
	app, _ := newTestDoor(t, origin, OffStore{}, nil)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		if status, _, _ := request(t, app, method, "/about/", map[string]string{"Cookie": "cms_session=visitor-session"}); status != http.StatusOK {
			t.Fatalf("%s /about/ status = %d, want 200", method, status)
		}
	}
	if got := leaked.Load(); got != nil {
		t.Fatalf("renderer received the session cookie: %v", got)
	}
}
