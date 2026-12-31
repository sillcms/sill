package httpapi

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestUnreadableRequestIsAnsweredInFixedWords(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	app := New(Deps{})
	done := make(chan error, 1)
	go func() { done <- app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for name, tc := range map[string]struct {
		request string
		status  int
	}{
		"broken header line": {"GET /healthz HTTP/1.1\r\nHost: x\r\nX-Marker: marker-1\r\nbroken marker-2 line\r\n\r\n", 400},
		"broken first line":  {"marker-1\r\nHost: x\r\nX-Marker: marker-2\r\n\r\n", 400},
		"headers too large":  {"GET /healthz HTTP/1.1\r\nHost: x\r\nX-Marker: " + strings.Repeat("marker-1", 4096) + "\r\n\r\n", 431},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", listener.Addr().String(), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tc.status, body)
			}
			var problem problemDetails
			if err := json.Unmarshal(body, &problem); err != nil {
				t.Fatalf("answer is no problem document: %v: %s", err, body)
			}
			if strings.Contains(string(body), "marker") {
				t.Errorf("answer quotes the request: %s", body)
			}
			if tc.status == 400 && problem.Detail != "The request could not be read." {
				t.Errorf("detail = %q", problem.Detail)
			}
		})
	}
}
