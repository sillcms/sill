package agentreadiness

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	res, err := NewRunner(true).Run(t.Context(), srv.URL)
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
	res, err := r.Run(t.Context(), srv.URL)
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
	res, err := NewRunner(true).Run(t.Context(), srv.URL)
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
		_, err := NewRunner(false).Run(context.Background(), u)
		if !errors.Is(err, ErrSite) {
			t.Errorf("Run(%q) err = %v, want ErrSite", u, err)
		}
	}
}

func TestRunnerRefusesPrivateServerEvenIfNameLooksPublic(t *testing.T) {
	srv := site(t)
	// A public-looking runner must not reach the loopback test server.
	if _, err := NewRunner(false).Run(t.Context(), srv.URL); !errors.Is(err, ErrSite) {
		t.Fatalf("err = %v", err)
	}
}

func TestTargetDropsCredentials(t *testing.T) {
	srv := site(t)
	res, err := NewRunner(true).Run(t.Context(), strings.Replace(srv.URL, "http://", "http://user:pw@", 1))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Target, "pw") || strings.Contains(res.Target, "user") {
		t.Fatalf("target = %q", res.Target)
	}
}
