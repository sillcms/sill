// Package agentreadiness scores how well a public site serves AI agents, by
// plain HTTP requests to the site's own address. scripts/agent-readiness.sh
// stays the full scan; this runs the checks that need only HTTP.
package agentreadiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"gocms/api/internal/botauth"
	"gocms/api/internal/settings"
)

const (
	StatusPass = "pass"
	StatusFail = "fail"

	bodyLimit      = 512 << 10
	requestTimeout = 5 * time.Second
	runTimeout     = 20 * time.Second
	fanOut         = 4
	maxRedirects   = 3
	// minTextRatio is the smallest share of a page's bytes that must be
	// visible text for it not to look like a script shell.
	minTextRatio = 0.15
	// missingPath is a path no site serves, to see what an unknown page answers.
	missingPath = "/agent-readiness-missing-page"
	agentsPage  = "the Agents screen (Settings, Agents)"
)

// ErrSite is returned when the site address cannot be checked. Its text is
// safe to show a client: it never carries the address.
var ErrSite = errors.New("agentreadiness: unusable site address")

// Check is one scored check. Message says what the run saw; Meaning and Fix
// are the same for every run.
type Check struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Meaning string `json:"meaning"`
	Fix     string `json:"fix"`
	Message string `json:"message"`
}

// Result is one run: Score is the share of passing checks, 0 to 100.
type Result struct {
	Score  int       `json:"score"`
	Passed int       `json:"passed"`
	Total  int       `json:"total"`
	Target string    `json:"target"`
	RanAt  time.Time `json:"ran_at"`
	Checks []Check   `json:"checks"`
}

// Runner runs the checks and keeps the last result in memory.
type Runner struct {
	client *http.Client
	// allowPrivate lets the site be a private or loopback address, for local
	// development. Production leaves it false.
	allowPrivate bool
	now          func() time.Time

	mu   sync.Mutex
	last *Result
}

// NewRunner returns a runner. Unless allowPrivate is set, its client refuses
// to dial a non-public address, so a hostname that changes its answer after
// Validate is still stopped.
func NewRunner(allowPrivate bool) *Runner {
	return &Runner{client: newClient(allowPrivate), allowPrivate: allowPrivate, now: time.Now}
}

func newClient(allowPrivate bool) *http.Client {
	var c *http.Client
	if allowPrivate {
		c = &http.Client{Timeout: requestTimeout}
	} else {
		c = botauth.PublicHTTPClient(requestTimeout)
	}
	// A redirect is followed only within the site's own host, so a page that
	// sends the run elsewhere is not fetched.
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return c
}

// Last returns the most recent result, or nil before the first run.
func (r *Runner) Last() *Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// Validate refuses a site address that is not an http(s) URL with a host, and,
// unless private addresses are allowed, one whose host is or resolves to a
// private, loopback or otherwise non-public address.
func (r *Runner) Validate(ctx context.Context, siteURL string) error {
	u, err := url.Parse(strings.TrimRight(siteURL, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%w: SITE_URL is not set to an http(s) address", ErrSite)
	}
	if r.allowPrivate {
		return nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return fmt.Errorf("%w: SITE_URL points at a private address", ErrSite)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !botauth.IsPublicAddr(ip) {
			return fmt.Errorf("%w: SITE_URL points at a private address", ErrSite)
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("%w: SITE_URL host does not resolve", ErrSite)
	}
	for _, a := range addrs {
		if !botauth.IsPublicAddr(a) {
			return fmt.Errorf("%w: SITE_URL points at a private address", ErrSite)
		}
	}
	return nil
}

// Run checks the site, stores the result and returns it.
func (r *Runner) Run(ctx context.Context, siteURL string) (Result, error) {
	if err := r.Validate(ctx, siteURL); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	base := strings.TrimRight(siteURL, "/")
	site := r.fetchAll(ctx, base)

	checks := make([]Check, 0, len(definitions))
	passed := 0
	for _, d := range definitions {
		ok, msg := d.run(site)
		c := Check{ID: d.id, Title: d.title, Status: StatusFail, Meaning: d.meaning, Fix: d.fix, Message: msg}
		if ok {
			c.Status = StatusPass
			passed++
		}
		checks = append(checks, c)
	}
	res := Result{
		Score:  int(math.Round(100 * float64(passed) / float64(len(checks)))),
		Passed: passed,
		Total:  len(checks),
		Target: shownTarget(base),
		RanAt:  r.now().UTC(),
		Checks: checks,
	}
	r.mu.Lock()
	r.last = &res
	r.mu.Unlock()
	return res, nil
}

// shownTarget drops credentials, which are used for the requests but never
// returned.
func shownTarget(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

// response is what the site answered to one request. err is set when there
// was no answer.
type response struct {
	status int
	header http.Header
	body   []byte
	err    error
}

func (r response) ok() bool { return r.err == nil && r.status == http.StatusOK }

func (r response) contentType() string { return strings.ToLower(r.header.Get("Content-Type")) }

type request struct {
	path, accept, userAgent string
}

const (
	browserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"
	gptBotUA  = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)"
	claudeUA  = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)"
)

// Every request the checks use, fetched once. The keys are the names the
// definitions read.
var requests = map[string]request{
	"home":         {path: "/", userAgent: browserUA},
	"home-md":      {path: "/", accept: "text/markdown", userAgent: browserUA},
	"home-gptbot":  {path: "/", userAgent: gptBotUA},
	"home-claude":  {path: "/", userAgent: claudeUA},
	"robots":       {path: "/robots.txt", userAgent: browserUA},
	"sitemap":      {path: "/sitemap-index.xml", userAgent: browserUA},
	"index-md":     {path: "/index.md", userAgent: browserUA},
	"llms":         {path: "/llms.txt", userAgent: browserUA},
	"llms-full":    {path: "/llms-full.txt", userAgent: browserUA},
	"agents-md":    {path: "/AGENTS.md", userAgent: browserUA},
	"api-catalog":  {path: "/.well-known/api-catalog", userAgent: browserUA},
	"missing-page": {path: missingPath, userAgent: browserUA},
}

func (r *Runner) fetchAll(ctx context.Context, base string) map[string]response {
	out := make(map[string]response, len(requests))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, fanOut)
	for name, req := range requests {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			res := r.fetch(ctx, base+req.path, req)
			mu.Lock()
			out[name] = res
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

func (r *Runner) fetch(ctx context.Context, target string, spec request) response {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return response{err: errors.New("bad request")}
	}
	req.Header.Set("User-Agent", spec.userAgent)
	if spec.accept != "" {
		req.Header.Set("Accept", spec.accept)
	}
	res, err := r.client.Do(req)
	if err != nil {
		// The error text can carry the address, which may hold credentials.
		return response{err: errors.New("the site could not be reached")}
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, bodyLimit))
	if err != nil {
		return response{err: errors.New("the answer could not be read")}
	}
	return response{status: res.StatusCode, header: res.Header, body: body}
}

type definition struct {
	id, title, meaning, fix string
	run                     func(map[string]response) (bool, string)
}

func describe(r response) string {
	if r.err != nil {
		return r.err.Error()
	}
	return fmt.Sprintf("HTTP %d", r.status)
}

// fileCheck passes when the file is served with status 200 and is not empty.
func fileCheck(name string) func(map[string]response) (bool, string) {
	return func(s map[string]response) (bool, string) {
		r := s[name]
		switch {
		case !r.ok():
			return false, "Not served (" + describe(r) + ")"
		case len(bytes.TrimSpace(r.body)) == 0:
			return false, "Served, but empty"
		}
		return true, "Served"
	}
}

var definitions = []definition{
	{
		id: "robots-txt", title: "robots.txt",
		meaning: "Crawlers and agents read robots.txt first to learn what they may fetch.",
		fix:     "Make the site serve /robots.txt with at least one User-agent group.",
		run: func(s map[string]response) (bool, string) {
			r := s["robots"]
			if !r.ok() {
				return false, "Not served (" + describe(r) + ")"
			}
			if len(directives(r.body, "user-agent")) == 0 {
				return false, "No User-agent line"
			}
			return true, "Valid robots.txt"
		},
	},
	{
		id: "sitemap", title: "Sitemap",
		meaning: "A sitemap lists the pages an agent can discover without crawling links.",
		fix:     "Make the site serve /sitemap-index.xml.",
		run: func(s map[string]response) (bool, string) {
			r := s["sitemap"]
			if !r.ok() {
				return false, "Not served (" + describe(r) + ")"
			}
			if !bytes.Contains(r.body, []byte("<sitemap")) && !bytes.Contains(r.body, []byte("<urlset")) {
				return false, "Served, but it is not a sitemap"
			}
			return true, "Valid sitemap"
		},
	},
	{
		id: "link-header-api-catalog", title: "API catalog Link header",
		meaning: "A Link header with rel=\"api-catalog\" on the home page points agents at the site's API catalog.",
		fix:     "Make the site's front door send a Link header with rel=\"api-catalog\" on the home page.",
		run: func(s map[string]response) (bool, string) {
			for _, v := range s["home"].header.Values("Link") {
				if strings.Contains(strings.ToLower(v), `rel="api-catalog"`) || strings.Contains(strings.ToLower(v), "rel=api-catalog") {
					return true, "Link header found"
				}
			}
			return false, "No api-catalog Link header on the home page"
		},
	},
	{
		id: "markdown-negotiation", title: "Markdown for agents",
		meaning: "A page asked for with Accept: text/markdown should answer with Markdown, which costs an agent fewer tokens than HTML.",
		fix:     "Switch Markdown copies on in " + agentsPage + ".",
		run: func(s map[string]response) (bool, string) {
			r := s["home-md"]
			if r.ok() && strings.HasPrefix(r.contentType(), "text/markdown") {
				return true, "The home page answers with Markdown"
			}
			if r.err != nil {
				return false, describe(r)
			}
			return false, fmt.Sprintf("Content type %q is not text/markdown", r.contentType())
		},
	},
	{
		id: "markdown-mirror", title: "Markdown copy of a page",
		meaning: "Each page has a .md address that serves the same content as Markdown.",
		fix:     "Switch Markdown copies on in " + agentsPage + ".",
		run: func(s map[string]response) (bool, string) {
			r := s["index-md"]
			if r.ok() && !strings.HasPrefix(r.contentType(), "text/html") {
				return true, "/index.md is served"
			}
			return false, "/index.md is not served as Markdown (" + describe(r) + ")"
		},
	},
	{
		id: "llms-txt", title: "llms.txt",
		meaning: "llms.txt is a short Markdown map of the site written for language models.",
		fix:     "Switch llms.txt on in " + agentsPage + ".",
		run:     fileCheck("llms"),
	},
	{
		id: "llms-full-txt", title: "llms-full.txt",
		meaning: "llms-full.txt holds the site's content in one Markdown file, so an agent can read it in one request.",
		fix:     "Switch llms-full.txt on in " + agentsPage + ".",
		run:     fileCheck("llms-full"),
	},
	{
		id: "agents-md", title: "AGENTS.md",
		meaning: "AGENTS.md tells coding and browsing agents how to use the site.",
		fix:     "Switch AGENTS.md on in " + agentsPage + ".",
		run:     fileCheck("agents-md"),
	},
	{
		id: "page-html-quality", title: "Text in the page",
		meaning: "A page that is mostly markup or script gives an agent little to read.",
		fix:     "Render the page's content as HTML on the server instead of building it in the browser.",
		run: func(s map[string]response) (bool, string) {
			r := s["home"]
			if !r.ok() || len(r.body) == 0 {
				return false, "The home page is not served (" + describe(r) + ")"
			}
			ratio := textRatio(r.body)
			msg := fmt.Sprintf("Text is %.1f%% of the HTML (at least %.0f%% needed)", ratio*100, minTextRatio*100)
			return ratio >= minTextRatio, msg
		},
	},
	{
		id: "json-ld", title: "JSON-LD",
		meaning: "JSON-LD blocks give agents the page's type, title and dates in a form they can parse.",
		fix:     "Switch the JSON-LD types on in " + agentsPage + ".",
		run: func(s map[string]response) (bool, string) {
			r := s["home"]
			if !r.ok() {
				return false, "The home page is not served (" + describe(r) + ")"
			}
			n := countJSONLD(r.body)
			if n == 0 {
				return false, "No JSON-LD block on the home page"
			}
			return true, fmt.Sprintf("%d JSON-LD block(s)", n)
		},
	},
	{
		id: "content-signal", title: "Content-Signal policy",
		meaning: "A Content-Signal line says whether AI may search, take input from or train on the content.",
		fix:     "Set the AI usage policy in " + agentsPage + ".",
		run: func(s map[string]response) (bool, string) {
			if len(directives(s["robots"].body, "content-signal")) > 0 || s["home"].header.Get("Content-Signal") != "" {
				return true, "Content-Signal policy found"
			}
			return false, "No Content-Signal in robots.txt or the page's headers"
		},
	},
	{
		id: "ai-bot-rules", title: "AI bot rules",
		meaning: "robots.txt names the AI crawlers it allows or blocks, instead of leaving them to the * group.",
		fix:     "Set a rule for each AI crawler in " + agentsPage + ".",
		run: func(s map[string]response) (bool, string) {
			for _, ua := range directives(s["robots"].body, "user-agent") {
				for _, known := range settings.KnownCrawlers {
					if strings.EqualFold(ua, known) {
						return true, "robots.txt names " + known
					}
				}
			}
			return false, "No User-agent line names a known AI crawler"
		},
	},
	{
		id: "x-robots-tag", title: "No blocking X-Robots-Tag",
		meaning: "An X-Robots-Tag header with noindex or none keeps agents and search engines away from the page.",
		fix:     "Remove the X-Robots-Tag noindex or none from the home page, in the front door or proxy that adds it.",
		run: func(s map[string]response) (bool, string) {
			r := s["home"]
			if r.err != nil {
				return false, describe(r)
			}
			for _, v := range r.header.Values("X-Robots-Tag") {
				for _, tok := range strings.FieldsFunc(strings.ToLower(v), func(c rune) bool { return c == ',' || c == ' ' }) {
					if tok == "noindex" || tok == "none" || tok == "noai" {
						return false, "X-Robots-Tag: " + v
					}
				}
			}
			return true, "No restricting X-Robots-Tag"
		},
	},
	{
		id: "bot-ua-differential", title: "Bots get the same page",
		meaning: "GPTBot and ClaudeBot should receive the same answer as a browser, not a block page.",
		fix:     "Stop the front door, CDN or firewall from answering AI crawlers differently from browsers.",
		run: func(s map[string]response) (bool, string) {
			home := s["home"]
			if home.err != nil {
				return false, describe(home)
			}
			for name, r := range map[string]response{"GPTBot": s["home-gptbot"], "ClaudeBot": s["home-claude"]} {
				if r.err != nil || r.status != home.status {
					return false, fmt.Sprintf("%s gets %s, a browser gets HTTP %d", name, describe(r), home.status)
				}
			}
			return true, fmt.Sprintf("GPTBot and ClaudeBot get the same HTTP %d as a browser", home.status)
		},
	},
	{
		id: "agent-friendly-404", title: "Real 404 for missing pages",
		meaning: "A page that does not exist should answer 404, so an agent does not index an error page as content.",
		fix:     "Make the site answer HTTP 404, not 200, for an address with no page.",
		run: func(s map[string]response) (bool, string) {
			r := s["missing-page"]
			if r.err == nil && r.status == http.StatusNotFound {
				return true, "A missing page answers 404"
			}
			return false, "A missing page answers " + describe(r) + ", not 404"
		},
	},
}

// directives returns the values of every line "name: value" in a robots.txt
// body, comparing the name without case.
func directives(body []byte, name string) []string {
	var out []string
	for _, line := range strings.Split(string(body), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), name) && strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

// textRatio is the share of the page's bytes that is visible text, leaving out
// script, style and template content.
func textRatio(page []byte) float64 {
	z := html.NewTokenizer(bytes.NewReader(page))
	text, skip := 0, 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return float64(text) / float64(len(page))
		case html.StartTagToken:
			if n, _ := z.TagName(); isHidden(string(n)) {
				skip++
			}
		case html.EndTagToken:
			if n, _ := z.TagName(); isHidden(string(n)) && skip > 0 {
				skip--
			}
		case html.TextToken:
			if skip == 0 {
				text += len(strings.TrimSpace(string(z.Text())))
			}
		}
	}
}

func isHidden(tag string) bool {
	return tag == "script" || tag == "style" || tag == "template" || tag == "noscript"
}

// countJSONLD counts the <script type="application/ld+json"> blocks whose
// body is valid JSON.
func countJSONLD(page []byte) int {
	n := 0
	z := html.NewTokenizer(bytes.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return n
		case html.StartTagToken:
			name, hasAttr := z.TagName()
			if string(name) != "script" || !hasAttr || !isJSONLD(z) {
				continue
			}
			var text strings.Builder
			tt := z.Next()
			for ; tt == html.TextToken; tt = z.Next() {
				text.Write(z.Text())
			}
			if tt == html.EndTagToken && json.Valid([]byte(strings.TrimSpace(text.String()))) {
				n++
			}
		}
	}
}

func isJSONLD(z *html.Tokenizer) bool {
	for {
		key, val, more := z.TagAttr()
		if string(key) == "type" {
			return strings.EqualFold(strings.TrimSpace(string(val)), "application/ld+json")
		}
		if !more {
			return false
		}
	}
}
