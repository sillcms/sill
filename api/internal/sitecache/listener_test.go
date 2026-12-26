package sitecache

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func serveOnLoopback(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return ln.Addr().String()
}

func TestFrontDoorClosesSlowHeaderConnection(t *testing.T) {
	usual := readTimeout
	t.Cleanup(func() { readTimeout = usual })
	readTimeout = time.Second
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), nil, nil)
	conn, err := net.Dial("tcp", serveOnLoopback(t, app))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: a\r\n")); err != nil {
		t.Fatal(err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(readTimeout + 5*time.Second))
	_, err = conn.Read(make([]byte, 1))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a connection with an unfinished request is still open after %s", readTimeout+5*time.Second)
	}
}

func TestFrontDoorRefusesOversizedBodyBeforeReadingIt(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), nil, nil)
	conn, err := net.Dial("tcp", serveOnLoopback(t, app))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("POST /x HTTP/1.1\r\nHost: a\r\nContent-Length: 4194304\r\n\r\n")); err != nil {
		t.Fatal(err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to an oversized Content-Length: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", resp.StatusCode)
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls = %d, want the refused request kept from the origin", got)
	}
}
