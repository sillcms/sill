package agentreadiness

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

const goodPage = `<html><head><script type="application/ld+json">{"@type":"WebSite"}</script></head><body><p>` +
	`Plenty of readable text here so the page is mostly text and not markup at all, which is what the ratio looks at.</p></body></html>`

func site(t *testing.T, off ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range off {
			if r.URL.Path == p {
				http.NotFound(w, r)
				return
			}
		}
		switch r.URL.Path {
		case "/":
			if strings.Contains(r.Header.Get("Accept"), "text/markdown") {
				w.Header().Set("Content-Type", "text/markdown")
				_, _ = w.Write([]byte("# Home"))
				return
			}
			w.Header().Set("Link", `</.well-known/api-catalog>; rel="api-catalog"`)
			w.Header().Set("Content-Signal", "search=yes")
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(goodPage))
		case "/robots.txt":
			_, _ = w.Write([]byte("User-agent: GPTBot\nAllow: /\n"))
		case "/sitemap-index.xml":
			_, _ = w.Write([]byte("<sitemapindex><sitemap></sitemap></sitemapindex>"))
		case "/index.md", "/llms.txt", "/llms-full.txt", "/AGENTS.md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Site"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func byID(res Result, id string) Check {
	for _, c := range res.Checks {
		if c.ID == id {
			return c
		}
	}
	return Check{}
}

func TestRunScoresEveryCheck(t *testing.T) {
	srv := site(t)
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Score != 100 || res.Passed != res.Total {
		for _, c := range res.Checks {
			if c.Status != StatusPass {
				t.Errorf("%s: %s", c.ID, c.Message)
			}
		}
		t.Fatalf("score = %d (%d of %d)", res.Score, res.Passed, res.Total)
	}
	for _, c := range res.Checks {
		if c.Meaning == "" || c.Fix == "" {
			t.Errorf("%s has no meaning or fix", c.ID)
		}
	}
}

func TestRunFailsLLMsTxtWhenSwitchedOff(t *testing.T) {
	srv := site(t, "/llms.txt")
	r := NewRunner(true)
	res, err := r.Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	c := byID(res, "llms-txt")
	if c.Status != StatusFail || !strings.Contains(c.Fix, "Agents screen") {
		t.Fatalf("llms-txt = %+v", c)
	}
	if byID(res, "llms-full-txt").Status != StatusPass {
		t.Fatalf("one switch must not fail the others: %+v", byID(res, "llms-full-txt"))
	}
	if res.Score >= 100 {
		t.Fatalf("score = %d", res.Score)
	}
	if last := r.Last(); last == nil || last.Score != res.Score {
		t.Fatalf("Last = %+v", last)
	}
}

func TestRunDoesNotFollowRedirectsOffTheSite(t *testing.T) {
	var hits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/secret", http.StatusFound)
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if hits != 0 {
		t.Fatalf("the run followed a redirect to another host %d times", hits)
	}
	if byID(res, "llms-txt").Status != StatusFail {
		t.Fatalf("a redirect is not a served file: %+v", byID(res, "llms-txt"))
	}
}

func TestRunRefusesPrivateAddresses(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8080", "http://localhost", "http://10.0.0.5/x", "http://[::1]/", "http://169.254.169.254/", "ftp://example.com", "", "not a url"} {
		_, err := NewRunner(false).Run(context.Background(), u, nil)
		if !errors.Is(err, ErrSite) {
			t.Errorf("Run(%q) err = %v, want ErrSite", u, err)
		}
	}
}

func TestDialGuardStopsAPublicLookingNameThatResolvesToLoopback(t *testing.T) {
	srv := site(t)
	r := NewRunner(false)
	// A test resolver: the name looks public, but dialing it reaches loopback.
	// Preflight validation is skipped on purpose; only the dial-time guard can
	// stop this request.
	tr := r.client.Transport.(*http.Transport).Clone()
	dial := tr.DialContext
	loopback := strings.TrimPrefix(srv.URL, "http://")
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, loopback)
	}
	r.client.Transport = tr
	res := r.fetch(t.Context(), "http://public-looking.example/robots.txt", request{userAgent: browserUA})
	if res.err == nil {
		t.Fatalf("the dial reached a loopback server: HTTP %d", res.status)
	}
}

func TestRunRejectsCredentialQueryAndFragment(t *testing.T) {
	for _, u := range []string{
		"http://user:pw@example.com", "http://example.com/?token=abc", "http://example.com?x=1",
		"http://example.com/#frag", "http://example.com/?",
	} {
		_, err := NewRunner(true).Run(t.Context(), u, nil)
		var ae AddressError
		if !errors.As(err, &ae) || strings.Contains(err.Error(), "abc") || strings.Contains(err.Error(), "pw") {
			t.Errorf("Run(%q) err = %v, want AddressError without the secret", u, err)
		}
	}
}

func TestRunProbesFromACleanedBase(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.RequestURI())
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL+"/blog//docs/../sub/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Target != srv.URL+"/blog/sub" {
		t.Fatalf("target = %q", res.Target)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/blog/sub/") || strings.Contains(p, "?") {
			t.Errorf("probe %q is not under the cleaned base", p)
		}
	}
	if len(paths) == 0 {
		t.Fatal("no probes")
	}
}

func TestRunStartsTheDeadlineBeforeValidation(t *testing.T) {
	r := NewRunner(false)
	var hasDeadline, called bool
	r.lookup = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		called = true
		_, hasDeadline = ctx.Deadline()
		return nil, errors.New("stub: no answer")
	}
	// The parent context has no deadline, so one seen by the lookup is the run's.
	if _, err := r.Run(context.Background(), "http://some-name.example", nil); !errors.Is(err, ErrSite) {
		t.Fatalf("err = %v", err)
	}
	if !called || !hasDeadline {
		t.Fatalf("lookup called = %v, with a deadline = %v; the lookup must run under the run's deadline", called, hasDeadline)
	}
}

func TestRunRefusesAnEscapedBasePath(t *testing.T) {
	for _, u := range []string{"http://example.com/teams/a%2Fb", "http://example.com/a/%2E%2E/b"} {
		_, err := NewRunner(true).Run(t.Context(), u, nil)
		var ae AddressError
		if !errors.As(err, &ae) {
			t.Errorf("Run(%q) err = %v, want AddressError", u, err)
		}
	}
}

func TestRunKeepsAPlainEscapedBasePath(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL+"/my%20blog/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Target != srv.URL+"/my%20blog" {
		t.Fatalf("target = %q", res.Target)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/my%20blog/") {
			t.Errorf("probe %q is not under the base", p)
		}
	}
}

func TestRunDoesNotFollowARedirectWithCredentials(t *testing.T) {
	var hits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landing" {
			hits.Add(1)
			return
		}
		http.Redirect(w, r, "http://user:pw@"+strings.TrimPrefix(srv.URL, "http://")+"/landing", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := NewRunner(true).Run(t.Context(), srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("followed a redirect with credentials %d times", n)
	}
}

func TestAdmitRunsOnlyForAUsableBaseURL(t *testing.T) {
	calls := 0
	admit := func() error { calls++; return nil }
	if _, err := NewRunner(true).Run(t.Context(), "ftp://x", admit); err == nil || calls != 0 {
		t.Fatalf("err = %v, calls = %d", err, calls)
	}
	srv := site(t)
	if _, err := NewRunner(true).Run(t.Context(), srv.URL, admit); err != nil || calls != 1 {
		t.Fatalf("err = %v, calls = %d", err, calls)
	}
	stop := errors.New("stop")
	if _, err := NewRunner(true).Run(t.Context(), srv.URL, func() error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err = %v", err)
	}
}

func TestTargetNeverCarriesAnythingButSchemeHostAndPath(t *testing.T) {
	srv := site(t)
	res, err := NewRunner(true).Run(t.Context(), srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Target != srv.URL {
		t.Fatalf("target = %q, want %q", res.Target, srv.URL)
	}
}

func TestFileChecksRejectTheHTMLFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(goodPage))
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"llms-txt", "llms-full-txt", "agents-md", "markdown-mirror"} {
		if c := byID(res, id); c.Status != StatusFail {
			t.Errorf("%s passed on an HTML fallback: %+v", id, c)
		}
	}
	// The same fallback with no Content-Type header and a doctype.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>nope</body></html>"))
	}))
	defer srv2.Close()
	res, err = NewRunner(true).Run(t.Context(), srv2.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := byID(res, "llms-txt"); c.Status != StatusFail {
		t.Errorf("llms-txt passed on a doctype body: %+v", c)
	}
}

func TestMarkdownMirrorNeedsATextBody(t *testing.T) {
	for name, tc := range map[string]struct{ ct, body string }{
		"empty":  {"text/markdown", ""},
		"binary": {"image/png", "\x89PNG"},
		"prefix": {"text/plainx", "# Site"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/index.md" {
				w.Header().Set("Content-Type", tc.ct)
				_, _ = w.Write([]byte(tc.body))
				return
			}
			http.NotFound(w, r)
		}))
		res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if c := byID(res, "markdown-mirror"); c.Status != StatusFail {
			t.Errorf("%s: mirror passed: %+v", name, c)
		}
	}
}

// botSite answers GPTBot with whatever botPage writes and every other client
// with goodPage.
func botSite(t *testing.T, botPage func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if strings.Contains(r.UserAgent(), "GPTBot") {
			botPage(w)
			return
		}
		_, _ = w.Write([]byte("<html><head><title>Home</title></head><body>" + strings.Repeat("<p>Readable words on the page.</p>", 20) + "</body></html>"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestBotDifferential(t *testing.T) {
	for name, tc := range map[string]struct {
		page func(w http.ResponseWriter)
		pass bool
	}{
		"same page": {func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("<html><head><title>Home</title></head><body>" + strings.Repeat("<p>Readable words on the page.</p>", 20) + "</body></html>"))
		}, true},
		"200 challenge page, other title": {func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("<html><head><title>Just a moment...</title></head><body>" + strings.Repeat("<p>Readable words on the page.</p>", 20) + "</body></html>"))
		}, false},
		"200 challenge page, tiny": {func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("<html><head><title>Home</title></head><body>wait</body></html>"))
		}, false},
		"403": {func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }, false},
		"206 with the same page": {func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("<html><head><title>Home</title></head><body>" + strings.Repeat("<p>Readable words on the page.</p>", 20) + "</body></html>"))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := NewRunner(true).Run(t.Context(), botSite(t, tc.page).URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := byID(res, "bot-ua-differential"); (got.Status == StatusPass) != tc.pass {
				t.Fatalf("got %+v, want pass=%v", got, tc.pass)
			}
		})
	}
}

func TestBotDifferentialFailsWhenEveryoneGets503(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := byID(res, "bot-ua-differential"); c.Status != StatusFail {
		t.Fatalf("all-503 passed: %+v", c)
	}
}

func TestTruncatedPageIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>" + strings.Repeat("<p>words words words</p>", bodyLimit/10) +
			`<script type="application/ld+json">{"@type":"WebSite"}</script></body></html>`))
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := byID(res, "json-ld")
	if c.Status != StatusFail || !strings.Contains(c.Message, "only the start was read") {
		t.Fatalf("json-ld = %+v", c)
	}
}

func TestTruncatedCountsSayTheyMayBeIncomplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Home</title><script type="application/ld+json">{"@type":"WebSite"}</script></head><body>` +
			strings.Repeat("<p>words words words</p>", bodyLimit/10) + "</body></html>"))
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := byID(res, "json-ld"); c.Status != StatusPass || !strings.Contains(c.Message, "may be incomplete") {
		t.Errorf("json-ld = %+v", c)
	}
	if c := byID(res, "bot-ua-differential"); c.Status != StatusPass || !strings.Contains(c.Message, "only the first 512 KiB") {
		t.Errorf("bot-ua-differential = %+v", c)
	}
}

func TestMessagesAreCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, "+strings.Repeat("é", 5000)+"\r")
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()
	res, err := NewRunner(true).Run(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := byID(res, "x-robots-tag")
	if c.Status != StatusFail || len(c.Message) > maxMessage || !utf8.ValidString(c.Message) {
		t.Fatalf("message = %d bytes: %q", len(c.Message), c.Message)
	}
}

func TestAdmitRunsBeforeTheHostIsLookedUp(t *testing.T) {
	r := NewRunner(false)
	lookups := 0
	r.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return nil, errors.New("stub: no answer")
	}
	stop := errors.New("stop")
	if _, err := r.Run(t.Context(), "http://some-name.example", func() error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the refusal from admit", err)
	}
	if lookups != 0 {
		t.Fatalf("%d lookups for a refused run, want none", lookups)
	}
}

func TestRunAcceptsLowerCaseEscapes(t *testing.T) {
	srv := site(t)
	res, err := NewRunner(true).Run(t.Context(), srv.URL+"/caf%c3%a9/", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Target != srv.URL+"/caf%C3%A9" {
		t.Fatalf("target = %q", res.Target)
	}
	if _, err := NewRunner(true).Run(t.Context(), srv.URL+"/a%2fb", nil); !errors.Is(err, ErrSite) {
		t.Fatalf("an escaped slash: err = %v, want ErrSite", err)
	}
}
