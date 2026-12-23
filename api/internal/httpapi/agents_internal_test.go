package httpapi

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestReachErrStateTimedOutDNSIsAnError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"dns timeout", fmt.Errorf("lookup: %w", &net.DNSError{Err: "i/o timeout", Name: "site.test", IsTimeout: true}), reachError},
		{"dns not found", fmt.Errorf("lookup: %w", &net.DNSError{Err: "no such host", Name: "site.test", IsNotFound: true}), reachNotReachable},
		{"refused", &net.OpError{Op: "dial", Err: fmt.Errorf("connection refused")}, reachNotReachable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reachErrState(c.err); got != c.want {
				t.Errorf("reachErrState() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAgentReachabilityHidesAnUnparsableSiteURL(t *testing.T) {
	got := agentReachability(t.Context(), "http://user:pw@site.test/%zz")
	if got.BaseURL != "" {
		t.Errorf("BaseURL = %q, want empty", got.BaseURL)
	}
	for _, p := range agentPaths {
		if got.Paths[p] != reachError {
			t.Errorf("Paths[%s] = %q, want %q", p, got.Paths[p], reachError)
		}
	}
}

func TestReachCacheChecksAgainAfterItsLifetime(t *testing.T) {
	checks := 0
	now := time.Now()
	cache := newReachCache(func(context.Context) agentReach {
		checks++
		return agentReach{BaseURL: fmt.Sprint(checks)}
	})
	cache.now = func() time.Time { return now }
	for _, step := range []struct {
		wait time.Duration
		want string
	}{{0, "1"}, {reachCacheTTL - time.Millisecond, "1"}, {time.Millisecond, "2"}} {
		now = now.Add(step.wait)
		got, err := cache.get(t.Context())
		if err != nil || got.BaseURL != step.want {
			t.Fatalf("after %s: check %q, %v, want %q", step.wait, got.BaseURL, err, step.want)
		}
	}
}

func TestPreviewURLKeepsTheSiteHost(t *testing.T) {
	for _, path := range []string{
		"/blog/@evil.example/",
		"//evil.example/x/",
		"/blog/x?u=http://evil.example#f/",
		"/blog/x\\@evil.example/",
	} {
		got, err := previewURL("https://user:secret@example.test/base/", path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("%q built %q: %v", path, got, err)
		}
		if u.Host != "example.test" || u.Path != "/base"+path || u.RawQuery != "" || u.Fragment != "" {
			t.Errorf("%q built %q: host %q path %q query %q fragment %q", path, got, u.Host, u.Path, u.RawQuery, u.Fragment)
		}
	}
}

func TestPreviewURLKeepsTheEscapedBasePath(t *testing.T) {
	got, err := previewURL("https://example.test/a%2Fb/", "/blog/x/")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://example.test/a%2Fb/blog/x/"; got != want {
		t.Errorf("previewURL = %q, want %q", got, want)
	}
}

func TestPreviewURLRefusesDotSegments(t *testing.T) {
	for _, tc := range []struct{ site, path string }{
		{"https://example.test/base/", "/../../evil.example/"},
		{"https://example.test/base/", "/blog/../x/"},
		{"https://example.test/base/", "/./blog/"},
		{"https://example.test/base/", "/blog/..\\x/.."},
		{"https://example.test/%2e%2e/", "/blog/"},
		{"https://example.test/a%2F..%2Fb/", "/blog/"},
	} {
		if got, err := previewURL(tc.site, tc.path); err == nil {
			t.Errorf("previewURL(%q, %q) = %q, want a refusal", tc.site, tc.path, got)
		}
	}
	// A dot inside a segment is a name, not a dot segment.
	if _, err := previewURL("https://example.test/", "/blog/a..b/v1.2/"); err != nil {
		t.Errorf("dots inside names refused: %v", err)
	}
}

func TestJSONLDBlocks(t *testing.T) {
	page := `<!doctype html><html><head>
<script data-type="application/ld+json">{"decoy":true}</script>
<script title="a > b" type="application/ld+json">{"first":1}</script>
<script type="text/javascript">var x = {"js":1};</script>
<SCRIPT TYPE='Application/LD+JSON' id=x>
  {"second":2}
</SCRIPT>
<script type="application/ld+json">not json</script>
<!-- <script type="application/ld+json">{"commented":1}</script> -->
</head></html>`
	got := jsonLDBlocks([]byte(page))
	if len(got) != 2 || string(got[0]) != `{"first":1}` || string(got[1]) != `{"second":2}` {
		t.Errorf("jsonLDBlocks = %s, want the first and second blocks only", got)
	}
}

func servePreview(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

func TestFetchPreviewCapsFinalTextAtTheLimit(t *testing.T) {
	// The cap cuts the 2-byte "é" in half; replacing the half with U+FFFD
	// would add bytes, so the final text is cut again to stay within the cap.
	body := strings.Repeat("a", previewBodyLimit-1) + "é" + "tail"
	target := servePreview(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
	got := fetchPreview(t.Context(), previewMarkdown, "/x.md", target)
	if len(got.Body) > previewBodyLimit || !utf8.ValidString(got.Body) || !got.Truncated {
		t.Errorf("body %d bytes, valid %v, truncated %v; want at most %d, valid, truncated", len(got.Body), utf8.ValidString(got.Body), got.Truncated, previewBodyLimit)
	}
}

func TestJSONLDBlocksDropsAScriptCutOffAtEOF(t *testing.T) {
	// The cap cut "12" after "1": "1" is valid JSON but not the page's value.
	page := `<script type="application/ld+json">{"first":1}</script>
<script type="application/ld+json">1`
	got := jsonLDBlocks([]byte(page))
	if len(got) != 1 || string(got[0]) != `{"first":1}` {
		t.Errorf("jsonLDBlocks = %s, want the complete first block only", got)
	}
}

func TestFetchPreviewMarksAFailedReadAsTruncated(t *testing.T) {
	// The site promises 100 bytes, sends 6 and closes, so the read fails mid-body.
	target := servePreview(t, func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n# Half")
		_ = buf.Flush()
	})
	got := fetchPreview(t.Context(), previewMarkdown, "/x.md", target)
	if got.Status != http.StatusOK || got.Error == "" || !got.Truncated || got.Body != "# Half" {
		t.Errorf("preview = %+v, want status 200, an error, truncated and the partial body", got)
	}
}
