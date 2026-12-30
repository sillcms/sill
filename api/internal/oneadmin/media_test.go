package oneadmin_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/oneadmin"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
)

// frontDoor runs the site's front door over one stored file and returns its origin.
func frontDoor(t *testing.T, key, mime string, body []byte) string {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(context.Background(), key, bytes.NewReader(body), int64(len(body)), mime); err != nil {
		t.Fatal(err)
	}
	app, err := sitecache.NewApp(sitecache.Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return "http://" + ln.Addr().String()
}

func TestAdminMediaCannotRunAsAnAdminPage(t *testing.T) {
	handler := oneadmin.NewHandler(oneadmin.Config{Root: t.TempDir(), SiteOrigin: frontDoor(t, "file.pdf", "application/pdf", []byte("%PDF-1.4\nmedia"))})
	for _, path := range []string{"/media/file.pdf", "/media/missing.pdf"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if got := res.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
			t.Errorf("%s CSP = %q, want script-free sandbox", path, got)
		}
		if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s nosniff = %q", path, got)
		}
		if strings.HasSuffix(path, "/file.pdf") && res.Header().Get("Content-Disposition") != "attachment" {
			t.Errorf("PDF disposition = %q, want attachment", res.Header().Get("Content-Disposition"))
		}
	}
}

func TestAdminPortServesUploadedImages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nimage bytes")
	handler := oneadmin.NewHandler(oneadmin.Config{Root: t.TempDir(), SiteOrigin: frontDoor(t, "2026/12/photo.png", "image/png", png)})

	for method, want := range map[string]string{http.MethodGet: string(png), http.MethodHead: ""} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(method, "/media/2026/12/photo.png", nil))

		if res.Code != http.StatusOK {
			t.Fatalf("%s status = %d %q, want 200", method, res.Code, res.Body.String())
		}
		if got := res.Body.String(); got != want {
			t.Errorf("%s body = %q, want %q", method, got, want)
		}
		if got := res.Header().Get("Content-Type"); got != "image/png" {
			t.Errorf("%s Content-Type = %q, want image/png", method, got)
		}
		if got := res.Header().Get("Content-Length"); got != "19" {
			t.Errorf("%s Content-Length = %q, want 19", method, got)
		}
	}
}
