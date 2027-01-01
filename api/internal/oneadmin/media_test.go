package oneadmin_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/oneadmin"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
)

func frontDoor(t *testing.T, key, mime string, body []byte) string {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(context.Background(), key, bytes.NewReader(body), int64(len(body)), mime); err != nil {
		t.Fatal(err)
	}
	return mediaFrontDoor(t, driver)
}

func mediaFrontDoor(t *testing.T, driver storage.Driver) string {
	t.Helper()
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
	origin := "http://" + ln.Addr().String()
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Head(origin + "/media/readiness.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return origin
}

func TestAdminMediaPassesPublicRedirectWithoutFollowingIt(t *testing.T) {
	var calls atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer cdn.Close()
	driver, err := storage.NewS3(storage.S3Config{
		Endpoint: cdn.URL, Bucket: "media", AccessKeyID: "test-key", SecretAccessKey: "test-secret", PublicURL: cdn.URL + "/assets",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: mediaFrontDoor(t, driver)})
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(method, "/media/photo.png", nil))
		if res.Code != http.StatusMovedPermanently || res.Header().Get("Location") != cdn.URL+"/assets/photo.png" {
			t.Errorf("%s redirect = %d %q", method, res.Code, res.Header().Get("Location"))
		}
		if got := res.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
			t.Errorf("redirect CSP = %q", got)
		}
		if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("redirect nosniff = %q", got)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("external calls = %d, want no redirect follow or storage reads", got)
	}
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

func TestAdminMediaStripsCredentialsAndCookies(t *testing.T) {
	target, err := url.Parse(frontDoor(t, "photo.png", "image/png", []byte("\x89PNG\r\n\x1a\nimage bytes")))
	if err != nil {
		t.Fatal(err)
	}
	peer := httputil.NewSingleHostReverseProxy(target)
	peer.ModifyResponse = func(r *http.Response) error {
		r.Header.Add("Set-Cookie", "session=untrusted; Path=/")
		r.Header.Set("Content-Security-Policy", "script-src 'unsafe-inline'")
		r.Header.Set("X-Content-Type-Options", "unsafe")
		return nil
	}
	seen := make(chan http.Header, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		peer.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: gateway.URL})
	req := httptest.NewRequest(http.MethodGet, "/media/photo.png", nil)
	req.Header.Set("Cookie", "session=admin")
	req.Header.Set("Authorization", "Bearer admin")
	req.Header.Set("Signature-Agent", `"https://bot.example"`)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("Accept", "image/*")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	forwarded := <-seen
	if got := forwarded.Get("Accept"); got != "image/*" {
		t.Errorf("forwarded Accept = %q, want the browser's", got)
	}
	delete(forwarded, "Accept")
	for name, values := range forwarded {
		t.Errorf("forwarded %s = %q", name, values)
	}
	if got := res.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Errorf("returned Set-Cookie = %q", got)
	}
	if got := res.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Errorf("CSP = %q, want sandbox", got)
	}
	if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("nosniff = %q", got)
	}
	for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options"} {
		if got := res.Header().Values(name); len(got) != 1 {
			t.Errorf("%s = %q, want exactly one header value", name, got)
		}
	}
}

func TestAdminMediaDropsTheReadBodyBeforeTheFrontDoor(t *testing.T) {
	type seen struct {
		body             string
		contentLength    int64
		transferEncoding []string
		trailerHeader    []string
		trailer          http.Header
	}
	seenCh := make(chan seen, 2)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			seenCh <- seen{body: "read error: " + err.Error()}
			return
		}
		seenCh <- seen{
			body:             string(body),
			contentLength:    r.ContentLength,
			transferEncoding: append([]string(nil), r.TransferEncoding...),
			trailerHeader:    append([]string(nil), r.Header.Values("Trailer")...),
			trailer:          r.Trailer.Clone(),
		}
		w.Header().Set("X-Media-Answer", "front-door")
		_, _ = w.Write([]byte("front answer"))
	}))
	defer gateway.Close()
	handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: gateway.URL})

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/media/photo.png", strings.NewReader("browser body"))
		req.Header.Set("Trailer", "X-Checksum")
		req.TransferEncoding = []string{"chunked"}
		req.Trailer = http.Header{"X-Checksum": []string{"abc"}}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		if res.Code != http.StatusOK || res.Header().Get("X-Media-Answer") != "front-door" {
			t.Errorf("%s answer = %d %q, want the unchanged front-door answer", method, res.Code, res.Header().Get("X-Media-Answer"))
		}
		got := <-seenCh
		if got.body != "" {
			t.Errorf("%s forwarded body = %q, want none", method, got.body)
		}
		if got.contentLength != 0 {
			t.Errorf("%s forwarded Content-Length = %d, want 0", method, got.contentLength)
		}
		if len(got.transferEncoding) != 0 {
			t.Errorf("%s forwarded Transfer-Encoding = %#v, want none", method, got.transferEncoding)
		}
		if len(got.trailerHeader) != 0 || len(got.trailer) != 0 {
			t.Errorf("%s forwarded trailers = header %#v trailer %#v, want none", method, got.trailerHeader, got.trailer)
		}
	}
}

func TestAdminMediaKeepsThePortBoundary(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("admin shell"), 0o600); err != nil {
		t.Fatal(err)
	}
	origin, err := url.Parse(frontDoor(t, "pending/private.png", "image/png", []byte("unchecked")))
	if err != nil {
		t.Fatal(err)
	}
	peer := httputil.NewSingleHostReverseProxy(origin)
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		peer.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	handler := oneadmin.NewHandler(oneadmin.Config{Root: root, SiteOrigin: gateway.URL})
	for _, path := range []string{
		"/media/pending/private.png", "/media/PENDING/private.png", "/media/missing.png",
		"/media/", "/media//", "/media///",
		"/media/../api/v1/admin/users", "/media/%2e%2e/api/v1/admin/users",
		"/media/a%2fb.png", "/media/a%2Fb.png", "/media/./photo.png",
		"/media/.%09./entries", "/media/.%0a./api/public/v1/entries", "/media/.%0D./_astro/app.js", "/media/..%09",
		"/media/%09../entries", "/media/photo%00.png", "/media/photo%7F.png",
		"/api/public/v1/entries", "/api/v1/public/entries",
	} {
		t.Run(path, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
			if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "admin shell") {
				t.Errorf("%s = %d %q, want 404 without shell", path, res.Code, res.Body.String())
			}
		})
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("front door calls = %d, want only the 3 unambiguous media reads", got)
	}
	for _, path := range []string{"/media", "/media-other", "/entries/entry-1"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusOK || res.Body.String() != "admin shell" {
			t.Errorf("%s = %d %q, want unchanged admin shell", path, res.Code, res.Body.String())
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodTrace, http.MethodConnect} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(method, "/media/photo.png", nil))
		if res.Code != http.StatusNotFound && res.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 404 or 405", method, res.Code)
		}
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("front door calls = %d, want no additional calls for non-media paths or methods", got)
	}
}

func TestAdminMediaPreservesRevalidation(t *testing.T) {
	handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: frontDoor(t, "photo.png", "image/png", []byte("\x89PNG\r\n\x1a\nimage bytes"))})
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/media/photo.png?v=2", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	if got := res.Header().Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
		t.Errorf("cache control = %q", got)
	}
	etag := res.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	req := httptest.NewRequest(http.MethodGet, "/media/photo.png?v=2", nil)
	req.Header.Set("If-None-Match", etag)
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusNotModified || res.Body.Len() != 0 {
		t.Errorf("conditional response = %d %q, want empty 304", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Errorf("304 CSP = %q", got)
	}
	if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("304 nosniff = %q", got)
	}
}

func TestAdminMediaUnavailableIsSafeBadGateway(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for _, origin := range []string{closed.URL, "://invalid", ""} {
		handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: origin})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/media/photo.png", nil))
		if res.Code != http.StatusBadGateway || res.Body.String() != "bad gateway\n" {
			t.Errorf("unavailable front door = %d %q, want generic 502", res.Code, res.Body.String())
		}
		if got := res.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
			t.Errorf("502 CSP = %q", got)
		}
		if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("502 nosniff = %q", got)
		}
	}
}

func TestAdminMediaBoundsAnUnresponsiveFrontDoor(t *testing.T) {
	oneadmin.SetMediaAnswerTimeout(t, 100*time.Millisecond)
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer stalled.Close()
	handler := oneadmin.NewHandler(oneadmin.Config{SiteOrigin: stalled.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/media/photo.png", nil).WithContext(ctx))
	if ctx.Err() != nil {
		t.Error("an unresponsive front door held the request until the caller gave up")
	}
	if res.Code != http.StatusBadGateway || res.Body.String() != "bad gateway\n" {
		t.Errorf("unresponsive front door = %d %q, want generic 502", res.Code, res.Body.String())
	}
}

func TestAdminMediaLetsALongDownloadFinish(t *testing.T) {
	oneadmin.SetMediaAnswerTimeout(t, 100*time.Millisecond)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for _, part := range []string{"one ", "two ", "three"} {
			_, _ = w.Write([]byte(part))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer slow.Close()
	admin := httptest.NewServer(oneadmin.NewHandler(oneadmin.Config{SiteOrigin: slow.URL}))
	defer admin.Close()
	res, err := http.Get(admin.URL + "/media/film.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "one two three" {
		t.Errorf("a download longer than the answer timeout = %q, %v; want the whole file", body, err)
	}
}
