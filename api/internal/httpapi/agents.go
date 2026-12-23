package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// agentPaths are the public files the admin's Agents tab reports on. The list
// is fixed so the route can never be pointed at another address.
var agentPaths = []string{"/robots.txt", "/llms.txt", "/AGENTS.md", "/.well-known/api-catalog", "/sitemap-index.xml"}

const (
	reachOn           = "on"
	reachNotReachable = "not_reachable"
	reachError        = "error"
	reachUnknown      = "unknown"
	reachFanOut       = 3
	reachBodyLimit    = 4 << 10
	// reachCacheTTL bounds the requests repeated checks can send to the site.
	// It is short because an administrator reloads the page to see what a
	// saved setting did.
	reachCacheTTL = 10 * time.Second
	// agentPreviewRate is the previews one user may fetch a minute. Each one
	// is a request to the public site that can take 3 seconds and 256 KiB.
	agentPreviewRate = 30
)

// reachClient is shared so checks reuse connections. No redirect is followed:
// a 3xx answer means the requested file is not served at that address.
var reachClient = &http.Client{
	Timeout: 3 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type agentReach struct {
	BaseURL string            `json:"base_url"`
	Paths   map[string]string `json:"paths"`
}

// reachCache keeps one answer for reachCacheTTL. Callers that arrive while a
// check runs wait for it instead of starting their own.
type reachCache struct {
	check func(context.Context) agentReach
	now   func() time.Time
	// turn holds one token; the check runs, and last and at are used, only by its holder.
	turn chan struct{}
	last agentReach
	at   time.Time
}

func newReachCache(check func(context.Context) agentReach) *reachCache {
	return &reachCache{check: check, now: time.Now, turn: make(chan struct{}, 1)}
}

func (r *reachCache) get(ctx context.Context) (agentReach, error) {
	select {
	case r.turn <- struct{}{}:
		defer func() { <-r.turn }()
	case <-ctx.Done():
		return agentReach{}, ctx.Err()
	}
	if r.at.IsZero() || r.now().Sub(r.at) >= reachCacheTTL {
		r.last = r.check(ctx)
		r.at = r.now()
	}
	return r.last, nil
}

func registerAgentRoutes(adm fiber.Router, d Deps) {
	reach := newReachCache(func(ctx context.Context) agentReach { return agentReachability(ctx, d.SiteURL) })
	adm.Get("/agents/reachability", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		res, err := reach.get(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, res)
	})
	limitPreviews := limitBy(newRateLimiter(agentPreviewRate), byUser, "too many previews; try again shortly")
	adm.Get("/agents/preview", auth.Require(auth.CapSettingsManage), limitPreviews, agentPreviewHandler(d))
}

// The admin runs on another origin than the public site, which sends no CORS
// headers on these files, so the browser cannot check them itself.
func agentReachability(ctx context.Context, siteURL string) agentReach {
	out := make(map[string]string, len(agentPaths))
	base := strings.TrimRight(siteURL, "/")
	u, err := url.Parse(base)
	if err != nil {
		// The raw value may carry credentials, so it is neither returned nor logged.
		for _, p := range agentPaths {
			out[p] = reachError
		}
		return agentReach{Paths: out}
	}
	if u.User != nil {
		// Credentials in SITE_URL are used for the checks but never returned or logged.
		shown := *u
		shown.User = nil
		return checkAgentPaths(ctx, base, strings.TrimRight(shown.String(), "/"), out)
	}
	return checkAgentPaths(ctx, base, base, out)
}

func checkAgentPaths(ctx context.Context, base, shown string, out map[string]string) agentReach {
	if base == "" {
		for _, p := range agentPaths {
			out[p] = reachUnknown
		}
		return agentReach{Paths: out}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, reachFanOut)
	for _, p := range agentPaths {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			state := reach(ctx, base+p)
			mu.Lock()
			out[p] = state
			mu.Unlock()
		})
	}
	wg.Wait()
	slog.DebugContext(ctx, "agent reachability", "site", shown, "result", out)
	return agentReach{BaseURL: shown, Paths: out}
}

func reach(ctx context.Context, url string) string {
	status, err := reachStatus(ctx, http.MethodHead, url)
	if err == nil && status == http.StatusMethodNotAllowed {
		status, err = reachStatus(ctx, http.MethodGet, url)
	}
	switch {
	case err != nil:
		return reachErrState(err)
	case status == http.StatusOK:
		return reachOn
	default:
		return reachNotReachable
	}
}

// A timeout is checked first: a DNS lookup that timed out is also a
// *net.DNSError, and it says nothing about whether the site is down.
func reachErrState(err error) string {
	var timeout interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return reachError
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	if (errors.As(err, &opErr) && opErr.Op == "dial") || errors.As(err, &dnsErr) {
		return reachNotReachable
	}
	return reachError
}

func reachStatus(ctx context.Context, method, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return 0, err
	}
	res, err := reachClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	// Draining a little lets the connection be reused; the content is not needed.
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, reachBodyLimit))
	return res.StatusCode, nil
}
