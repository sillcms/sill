package httpapi_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/importer"
	"gocms/api/internal/media"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// withUploads gives an app everything the upload routes need.
func withUploads(t *testing.T, mediaMax int64) func(*httpapi.Deps) {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return func(d *httpapi.Deps) {
		jobs := testdb.Jobs(t, d.Pool)
		d.Media = media.NewStore(d.Pool, driver, &testdb.Notifier{}, jobs)
		d.MediaMaxBytes = mediaMax
		d.Imports = importer.NewStore(d.Pool, jobs, driver)
	}
}

// rawConn is a client connection to app on which a test decides how much of a
// request it sends.
type rawConn struct {
	net.Conn
	r *bufio.Reader
}

func dialApp(t *testing.T, app *fiber.App) *rawConn {
	t.Helper()
	_ = app.Handler() // builds the route tree ServeConn reads
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var served sync.WaitGroup
	served.Go(func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = app.Server().ServeConn(conn)
		_ = conn.Close()
	})
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		_ = ln.Close()
		served.Wait()
	})
	return &rawConn{Conn: conn, r: bufio.NewReader(conn)}
}

func (c *rawConn) send(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(c, s); err != nil {
		t.Fatalf("send: %v", err)
	}
}

// answer reads one response. The deadline is far under the server's read
// timeout, so an answer that waits for the rest of the body fails the test.
func (c *rawConn) answer(t *testing.T) (*http.Response, string) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(c.r, nil)
	if err != nil {
		t.Fatalf("no answer before the rest of the body was sent: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func requestHead(method, path, token string, headers ...string) string {
	head := method + " " + path + " HTTP/1.1\r\nHost: cms.test\r\n"
	if token != "" {
		head += "Authorization: Bearer " + token + "\r\n"
	}
	for _, h := range headers {
		head += h + "\r\n"
	}
	return head + "\r\n"
}

const multipartType = "Content-Type: multipart/form-data; boundary=x"

// filePart starts a multipart file of at least n bytes and leaves it open.
func filePart(n int) string {
	return "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n" + strings.Repeat("a", n)
}

var uploadPaths = []struct{ method, path string }{
	{http.MethodPost, "/api/v1/admin/media"},
	{http.MethodPut, "/api/v1/admin/media/" + uuid.NewString() + "/file"},
	{http.MethodPost, "/api/v1/admin/imports/wordpress/wxr"},
}

func TestUploadIsRefusedBeforeItsBodyArrives(t *testing.T) {
	app, pool := newApp(t, withUploads(t, 10<<20))
	contributor := roleToken(t, pool, "contributor")
	for _, u := range uploadPaths {
		for _, caller := range []struct {
			name, token string
			want        int
		}{{"anonymous", "", 401}, {"contributor", contributor, 403}} {
			t.Run(u.method+" "+u.path+" "+caller.name, func(t *testing.T) {
				conn := dialApp(t, app)
				conn.send(t, requestHead(u.method, u.path, caller.token, multipartType, "Content-Length: 9000000")+filePart(20_000))
				resp, body := conn.answer(t)
				if resp.StatusCode != caller.want || !resp.Close {
					t.Fatalf("declared length: %d %s close=%v, want %d and a closed connection", resp.StatusCode, body, resp.Close, caller.want)
				}

				part := filePart(20_000)
				conn = dialApp(t, app)
				conn.send(t, requestHead(u.method, u.path, caller.token, multipartType, "Transfer-Encoding: chunked")+
					fmt.Sprintf("%x\r\n%s\r\n", len(part), part))
				if resp, body := conn.answer(t); resp.StatusCode != caller.want {
					t.Fatalf("chunked: %d %s, want %d", resp.StatusCode, body, caller.want)
				}
			})
		}
	}
}

func TestConnectionStaysUsableAfterASmallRefusedUpload(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	part := filePart(100_000)
	for name, framed := range map[string]string{
		"declared length": requestHead("POST", "/api/v1/admin/media", "", multipartType, fmt.Sprintf("Content-Length: %d", len(part))) + part,
		"chunked": requestHead("POST", "/api/v1/admin/media", "", multipartType, "Transfer-Encoding: chunked") +
			fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(part), part),
	} {
		t.Run(name, func(t *testing.T) {
			conn := dialApp(t, app)
			conn.send(t, framed)
			if resp, body := conn.answer(t); resp.StatusCode != http.StatusUnauthorized || resp.Close {
				t.Fatalf("upload = %d %s close=%v, want 401 on a kept connection", resp.StatusCode, body, resp.Close)
			}
			conn.send(t, requestHead("GET", "/healthz", ""))
			if resp, body := conn.answer(t); resp.StatusCode != http.StatusOK || body != "ok" {
				t.Fatalf("next request = %d %q, want the health check's answer", resp.StatusCode, body)
			}
		})
	}
}

func TestOrdinaryRoutesReadOnlyASmallBody(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	for _, r := range []struct{ method, path string }{
		{"POST", "/api/v1/admin/session"},
		{"POST", "/api/v1/admin/entries"},
		{"POST", "/api/v1/admin/media/uploads"},
		{"POST", "/oauth/token"},
		{"POST", "/mcp"},
		{"POST", "/no-such-route"},
	} {
		t.Run(r.path, func(t *testing.T) {
			conn := dialApp(t, app)
			conn.send(t, requestHead(r.method, r.path, adminToken, "Content-Type: application/json", fmt.Sprintf("Content-Length: %d", httpapi.MaxRequestBody+1))+
				`{"a":"`+strings.Repeat("a", 20_000))
			resp, body := conn.answer(t)
			if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, `"code":"too_large"`) || !resp.Close {
				t.Fatalf("declared length = %d %s close=%v, want a 413 problem and a closed connection", resp.StatusCode, body, resp.Close)
			}

			conn = dialApp(t, app)
			conn.send(t, requestHead(r.method, r.path, adminToken, "Content-Type: application/json", "Transfer-Encoding: chunked")+
				fmt.Sprintf("%x\r\n%s", 60<<20, strings.Repeat("a", httpapi.MaxRequestBody+1)))
			if resp, body := conn.answer(t); resp.StatusCode != http.StatusRequestEntityTooLarge {
				t.Fatalf("chunked = %d %s, want 413", resp.StatusCode, body)
			}
		})
	}
}

func TestOrdinaryBodyIsReadHoweverItIsFramed(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	entry := func(slug string) string {
		return fmt.Sprintf(`{"type":"post","lang":"en","slug":%q,"title":"T","body":[{"_type":"block","children":[{"_type":"span","text":%q}]}]}`,
			slug, strings.Repeat("a", 300_000))
	}
	conn := dialApp(t, app)
	body := entry("declared")
	conn.send(t, requestHead("POST", "/api/v1/admin/entries", adminToken, "Content-Type: application/json", fmt.Sprintf("Content-Length: %d", len(body)))+body)
	if resp, out := conn.answer(t); resp.StatusCode != http.StatusCreated {
		t.Fatalf("declared length = %d %.200s, want 201", resp.StatusCode, out)
	}
	body = entry("chunked")
	conn.send(t, requestHead("POST", "/api/v1/admin/entries", adminToken, "Content-Type: application/json", "Transfer-Encoding: chunked")+
		fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(body), body))
	if resp, out := conn.answer(t); resp.StatusCode != http.StatusCreated {
		t.Fatalf("chunked on the same connection = %d %.200s, want 201", resp.StatusCode, out)
	}
	body = entry("expect")
	conn.send(t, requestHead("POST", "/api/v1/admin/entries", adminToken, "Content-Type: application/json", "Expect: 100-continue", fmt.Sprintf("Content-Length: %d", len(body))))
	if resp, _ := conn.answer(t); resp.StatusCode != http.StatusContinue {
		t.Fatalf("Expect answer = %d, want 100", resp.StatusCode)
	}
	conn.send(t, body)
	if resp, out := conn.answer(t); resp.StatusCode != http.StatusCreated {
		t.Fatalf("after 100-continue = %d %.200s, want 201", resp.StatusCode, out)
	}
}

func gzipped(t *testing.T, s string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := io.WriteString(w, s); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestCompressedBodyCannotExpandPastTheLimit(t *testing.T) {
	app, pool := newApp(t, withUploads(t, 10<<20))
	post := func(slug, padding string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/entries",
			gzipped(t, `{"type":"post","lang":"en","slug":"`+slug+`","title":"T"`+padding+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := post("small-gzip", ""); status != http.StatusCreated {
		t.Fatalf("small compressed entry = %d, want 201", status)
	}
	if status := post("big-gzip", strings.Repeat(" ", httpapi.MaxRequestBody)); status < 400 || status >= 500 {
		t.Fatalf("compressed body over the limit = %d, want a 4xx", status)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = 'big-gzip'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("entries saved from the oversized body = %d, %v, want 0", n, err)
	}
}

// noise returns n bytes after a PNG signature: enough to tell uploads apart.
func noise(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 0))
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(r.Uint32())
	}
	return out
}

// A streamed upload must reach the idempotency check whole: a key reused with
// another file is a mistake the caller has to hear about.
func TestUploadIdempotencyKeyComparesTheWholeFile(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	// Same first 20 KB, different ends. Trailing bytes after the image are ignored by the decoder.
	file := append(pngBytes(t), noise(20_000, 1)...)
	other := append(bytes.Clone(file), "different end"...)
	if status, out := uploadWithMultipart(t, app, author, "a.png", file, "", "", "", "whole-file"); status != http.StatusCreated {
		t.Fatalf("first upload = %d %s, want 201", status, out)
	}
	if status, out := uploadWithMultipart(t, app, author, "a.png", file, "", "", "", "whole-file"); status != http.StatusCreated {
		t.Fatalf("replay = %d %s, want the stored 201", status, out)
	}
	if status, out := uploadWithMultipart(t, app, author, "a.png", other, "", "", "", "whole-file"); status != http.StatusUnprocessableEntity {
		t.Fatalf("same key, other file = %d %s, want 422", status, out)
	}
}

// An editor who picks a file over the limit must see why, so the server reads
// the refused file to its end before it answers.
func TestOversizedUploadGetsAReadableAnswer(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 1<<20))
	part := filePart(8<<20) + "\r\n--x--\r\n"
	conn := dialApp(t, app)
	var sent sync.WaitGroup
	sent.Go(func() {
		_, _ = io.WriteString(conn, requestHead("POST", "/api/v1/admin/media", adminToken, multipartType, fmt.Sprintf("Content-Length: %d", len(part)))+part)
	})
	resp, body := conn.answer(t)
	sent.Wait()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "file is too large") || resp.Close {
		t.Fatalf("oversized upload = %d %s close=%v, want 413 file is too large on a kept connection", resp.StatusCode, body, resp.Close)
	}
}

// deadlineConn records how far ahead the server sets its read deadline, and
// what was left of it each time bytes arrived.
type deadlineConn struct {
	net.Conn
	mu            sync.Mutex
	deadline      time.Time
	longest       time.Duration
	arrivedWithin []time.Duration // 0 is no deadline
}

func (c *deadlineConn) SetReadDeadline(at time.Time) error {
	c.mu.Lock()
	c.deadline = at
	c.longest = max(c.longest, time.Until(at))
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(at)
}

func (c *deadlineConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 {
		var left time.Duration
		if !c.deadline.IsZero() {
			left = time.Until(c.deadline)
		}
		c.arrivedWithin = append(c.arrivedWithin, left)
	}
	return n, err
}

// pipeConn connects to app over an unbuffered pipe: a send returns only once
// the server has read all of it.
func pipeConn(t *testing.T, app *fiber.App) (*rawConn, *deadlineConn) {
	t.Helper()
	_ = app.Handler()
	client, server := net.Pipe()
	conn := &deadlineConn{Conn: server}
	var served sync.WaitGroup
	served.Go(func() { _ = app.Server().ServeConn(conn); _ = server.Close() })
	t.Cleanup(func() {
		_ = client.Close()
		served.Wait()
	})
	if err := client.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return &rawConn{Conn: client, r: bufio.NewReader(client)}, conn
}

func TestRequestAfterAnUploadGetsTheOrdinaryReadDeadline(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	c, conn := pipeConn(t, app)
	form := filePart(0) + string(pngBytes(t)) + "\r\n--x--\r\n"
	c.send(t, requestHead("POST", "/api/v1/admin/media", adminToken, multipartType, fmt.Sprintf("Content-Length: %d", len(form)))+form)
	if resp, body := c.answer(t); resp.StatusCode != http.StatusCreated || resp.Close {
		t.Fatalf("upload = %d %s close=%v, want 201 on a kept connection", resp.StatusCode, body, resp.Close)
	}
	conn.mu.Lock()
	upload, reads := conn.longest, len(conn.arrivedWithin)
	conn.mu.Unlock()
	if upload < 319*time.Second {
		t.Fatalf("upload read deadline = %s, want time for a slow full-size file", upload)
	}
	c.send(t, requestHead("GET", "/healthz", ""))
	c.answer(t)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if got := conn.arrivedWithin[reads]; got <= 0 || got > time.Minute {
		t.Errorf("next request read deadline = %s, want at most a minute", got)
	}
}

func TestOnlyAnAllowedUploadGetsTheLongReadDeadline(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	longest := func(method, path, token, contentType, body string) time.Duration {
		c, conn := pipeConn(t, app)
		c.send(t, requestHead(method, path, token, contentType, "Connection: close", fmt.Sprintf("Content-Length: %d", len(body)))+body)
		c.answer(t)
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return conn.longest
	}
	form := filePart(10) + "\r\n--x--\r\n"
	if got := longest("POST", "/api/v1/admin/session", "", "Content-Type: application/json", `{}`); got > time.Minute {
		t.Errorf("ordinary request read deadline = %s, want at most a minute", got)
	}
	if got := longest("POST", "/api/v1/admin/media", "", multipartType, form); got > time.Minute {
		t.Errorf("anonymous upload read deadline = %s, want at most a minute", got)
	}
	// A 10 MiB upload at 32 KiB/s takes 320 seconds.
	if got := longest("POST", "/api/v1/admin/media", adminToken, multipartType, form); got < 319*time.Second {
		t.Errorf("allowed upload read deadline = %s, want time for a slow full-size file", got)
	}
}

// A restore waits for admitted writes, so an upload counts as one only once
// its body has arrived.
func TestUploadMeetsTheRestoreFenceAfterItsBody(t *testing.T) {
	env := newBackupApp(t)
	uploads := withUploads(t, 10<<20)
	app, _ := newAppWithPool(t, env.pool, uploads, func(d *httpapi.Deps) { d.Backups = env.store })
	for _, u := range uploadPaths {
		if _, err := env.pool.Exec(t.Context(), `DELETE FROM restore_drills`); err != nil {
			t.Fatal(err)
		}
		conn, _ := pipeConn(t, app)
		// More than the server reads ahead of the handler.
		start, end := filePart(100_000), "\r\n--x--\r\n"
		conn.send(t, requestHead(u.method, u.path, adminToken, multipartType, "Expect: 100-continue", fmt.Sprintf("Content-Length: %d", len(start+end))))
		if resp, _ := conn.answer(t); resp.StatusCode != http.StatusContinue {
			t.Fatalf("Expect answer = %d, want 100", resp.StatusCode)
		}
		conn.send(t, start) // returns once the handler is reading the body
		if _, err := env.pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced) VALUES ($1, 'restore', 'running', true)`, uuid.New()); err != nil {
			t.Fatal(err)
		}
		conn.send(t, end)
		if resp, body := conn.answer(t); resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s %s finished during a restore = %d %s, want 503", u.method, u.path, resp.StatusCode, body)
		}
	}
}

func TestEncodedUploadIsRefusedBeforeItsBodyArrives(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	for name, headers := range map[string][]string{
		"gzip":             {"Content-Encoding: gzip"},
		"empty":            {"Content-Encoding: "},
		"empty, then gzip": {"Content-Encoding: ", "content-encoding: gzip"},
	} {
		for _, u := range uploadPaths {
			conn := dialApp(t, app)
			head := requestHead(u.method, u.path, adminToken, append([]string{multipartType, "Content-Length: 9000000"}, headers...)...)
			conn.send(t, head+filePart(20_000))
			if resp, body := conn.answer(t); resp.StatusCode != http.StatusUnsupportedMediaType {
				t.Fatalf("%s: %s %s = %d %s, want 415", name, u.method, u.path, resp.StatusCode, body)
			}
		}
	}
}

// The front door writes a whole request to the API before it reads the
// answer, so the API must take in the body even when it refuses the caller.
func TestInProcessRequestWithABodyIsAnswered(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	transport := sitecache.NewInProcessAPITransport(app)
	for _, path := range []string{"/mcp", "/oauth/token", "/api/v1/admin/session"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://api.test"+path, strings.NewReader(strings.Repeat("a", 1<<20)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("%s = %d, want a 4xx", path, resp.StatusCode)
		}
	}
}
