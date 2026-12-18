package sitecache

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/storage"
)

func TestSiteServesMediaWithRevalidatingHeaders(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("%PDF-1.4\nmedia")
	if err := driver.Put(context.Background(), "2026/12/file.pdf", bytes.NewReader(body), int64(len(body)), "application/pdf"); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/media/2026/12/file.pdf", nil))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %q", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/pdf" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != "attachment" {
		t.Errorf("Content-Disposition = %q", got)
	}
	etag := resp.Header.Get("ETag")
	resp.Body.Close()
	if etag == "" {
		t.Fatal("local media response has no ETag")
	}
	req := httptest.NewRequest("GET", "/media/2026/12/file.pdf", nil)
	req.Header.Set("If-None-Match", etag)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 304 {
		t.Fatalf("conditional local media status = %d, want 304", resp.StatusCode)
	}
	resp.Body.Close()

	// A replace overwrites the same key, so the old validator must miss.
	replaced := []byte("%PDF-1.4\nreplaced media")
	if err := driver.Put(context.Background(), "2026/12/file.pdf", bytes.NewReader(replaced), int64(len(replaced)), "application/pdf"); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/media/2026/12/file.pdf", nil)
	req.Header.Set("If-None-Match", etag)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	got, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !bytes.Equal(got, replaced) {
		t.Fatalf("conditional request after replace = %d %q, want 200 with the new bytes", resp.StatusCode, got)
	}
}

func TestUnknownMediaIsPlain404(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/media/missing.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 404 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
}

type fakeMediaDriver struct {
	body      []byte
	publicURL string
	opens     int
}

func (d *fakeMediaDriver) Put(context.Context, string, io.Reader, int64, string) error { return nil }
func (d *fakeMediaDriver) Delete(context.Context, string) error                        { return nil }
func (d *fakeMediaDriver) PublicURL(string) string                                     { return d.publicURL }
func (d *fakeMediaDriver) Open(context.Context, string) (io.ReadCloser, error) {
	d.opens++
	return &fakeMediaObject{Reader: bytes.NewReader(d.body), size: int64(len(d.body))}, nil
}

type fakeMediaObject struct {
	*bytes.Reader
	size int64
}

func (o *fakeMediaObject) Close() error { return nil }
func (o *fakeMediaObject) Size() int64  { return o.size }
func (o *fakeMediaObject) ETag() string { return `"abc123"` }
func (o *fakeMediaObject) LastModified() time.Time {
	return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
}

func TestMediaStreamsWithConditionalHeaders(t *testing.T) {
	body := []byte("\x89PNG\r\n\x1a\nmedia")
	driver := &fakeMediaDriver{body: body}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/media/2026/12/a.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != `"abc123"` {
		t.Fatalf("ETag = %q", got)
	}
	if got := resp.Header.Get("Last-Modified"); got != "Tue, 01 Dec 2026 12:00:00 GMT" {
		t.Fatalf("Last-Modified = %q", got)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %x", got)
	}
	resp.Body.Close()

	req := httptest.NewRequest("GET", "/media/2026/12/a.png", nil)
	req.Header.Set("If-None-Match", `"other", W/"abc123"`)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 304 {
		t.Fatalf("conditional status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp, err = app.Test(httptest.NewRequest("HEAD", "/media/2026/12/a.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Length") != "13" {
		t.Fatalf("HEAD status/length = %d/%q", resp.StatusCode, resp.Header.Get("Content-Length"))
	}
	resp.Body.Close()
}

func TestMediaRedirectsToPublicURL(t *testing.T) {
	driver := &fakeMediaDriver{publicURL: "https://media.example.com/assets/2026/12/a.png"}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/media/2026/12/a.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 301 || resp.Header.Get("Location") != driver.publicURL {
		t.Fatalf("redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if driver.opens != 0 {
		t.Fatalf("redirect opened object %d times", driver.opens)
	}
	resp.Body.Close()
}

func TestMediaNeverServesUncheckedUploads(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(t.Context(), "pending/2026/05/a.png", strings.NewReader("unchecked"), 9, "image/png"); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/media/pending/2026/05/a.png", "/media/Pending/2026/05/a.png", "/media/PENDING/2026/05/a.png"} {
		if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusNotFound {
			t.Fatalf("pending upload %s = %d %q, want 404", path, status, body)
		}
	}
}

func TestDeletingMediaPurgesImageDerivatives(t *testing.T) {
	const id = "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10"
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if renders.Add(1) > 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "old image bytes")
	})
	cache := NewMemoryStore(1 << 20)
	app := newImageTestDoor(t, origin, cache)
	path := "/_image/?href=%2Fmedia%2F2026%2F12%2F" + id + ".png&w=640&f=webp&q=85"

	if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusOK || string(body) != "old image bytes" {
		t.Fatalf("first image response = %d %q", status, body)
	}
	if err := cache.PurgeTags(context.Background(), []string{"media:" + id}); err != nil {
		t.Fatal(err)
	}
	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status == http.StatusOK || string(body) == "old image bytes" {
		t.Fatalf("after deleting the media = %d %q, want the derivative gone", status, body)
	}
	if got := renders.Load(); got != 2 {
		t.Fatalf("renderer calls = %d, want 2: the purged derivative was served from cache", got)
	}
}

// A render that read the old bytes before the delete's purge can finish after
// it. Its copy must not be served as fresh: the cache stamps the render with
// the purge generation read before the request went out.
func TestRenderPausedAcrossTheMediaPurgeDoesNotRefillTheCache(t *testing.T) {
	const id = "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10"
	var renders atomic.Int64
	read := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRender := func() { releaseOnce.Do(func() { close(release) }) }
	// A defer, not t.Cleanup: the server.Close cleanup newImageTestDoor adds
	// later would run first and wait forever on the paused handler.
	defer releaseRender()
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if renders.Add(1) > 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		oldBytes := "old image bytes"
		close(read)
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, oldBytes)
	})
	cache := NewMemoryStore(1 << 20)
	app := newImageTestDoor(t, origin, cache)
	path := "/_image/?href=%2Fmedia%2F2026%2F12%2F" + id + ".png&w=640&f=webp&q=85"

	type pausedResult struct {
		body string
		err  error
	}
	paused := make(chan pausedResult, 1)
	go func() {
		// Not request(): t.Fatalf must not run off the test goroutine.
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), fiber.TestConfig{Timeout: 3 * time.Second})
		if err != nil {
			paused <- pausedResult{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		paused <- pausedResult{body: string(body), err: err}
	}()
	select {
	case <-read:
	case res := <-paused:
		t.Fatalf("the first request ended before it reached the origin: %q, %v", res.body, res.err)
	case <-time.After(3 * time.Second):
		t.Fatal("the first request never reached the origin")
	}
	// The delete's purge, then the one after the object delete.
	for range 2 {
		if err := cache.PurgeTags(context.Background(), []string{"media:" + id}); err != nil {
			t.Fatal(err)
		}
	}
	releaseRender()
	if res := <-paused; res.err != nil || res.body != "old image bytes" {
		t.Fatalf("paused render body = %q, %v; want the bytes it read", res.body, res.err)
	}

	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status == http.StatusOK || string(body) == "old image bytes" {
		t.Fatalf("after the purge = %d %q, want the old bytes gone from the cache", status, body)
	}
	if got := renders.Load(); got != 2 {
		t.Fatalf("renderer calls = %d, want 2: the paused render refilled the cache", got)
	}
}

func TestMediaTagFromImageHref(t *testing.T) {
	const id = "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10"
	for href, want := range map[string]string{
		"/media/2026/12/" + id + ".png":                    "media:" + id,
		"https://cdn.example.com/2026/12/" + id + ".webp":  "media:" + id,
		"http://localhost:8080/media/2026/12/" + id + ".j": "media:" + id,
		"/media/2026/12/photo.png":                         "",
		"/_astro/hero.png":                                 "",
	} {
		if got := mediaTag(href); got != want {
			t.Errorf("mediaTag(%q) = %q, want %q", href, got, want)
		}
	}
}
