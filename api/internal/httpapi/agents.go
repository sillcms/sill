package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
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
)

// reachClient is shared so checks reuse connections. A redirect to another
// host is not followed: its 3xx counts as the answer.
var reachClient = &http.Client{
	Timeout: 3 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Host != via[0].URL.Host {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

func registerAgentRoutes(adm fiber.Router, d Deps) {
	adm.Get("/agents/reachability", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		return sendData(c, fiber.StatusOK, agentReachability(c.Context(), d.SiteURL))
	})
}

// The admin runs on another origin than the public site, which sends no CORS
// headers on these files, so the browser cannot check them itself.
func agentReachability(ctx context.Context, siteURL string) map[string]string {
	out := make(map[string]string, len(agentPaths))
	base := strings.TrimRight(siteURL, "/")
	if base == "" {
		for _, p := range agentPaths {
			out[p] = reachUnknown
		}
		return out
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
	slog.DebugContext(ctx, "agent reachability", "site", base, "result", out)
	return out
}

func reach(ctx context.Context, url string) string {
	status, err := reachStatus(ctx, http.MethodHead, url)
	if err == nil && status == http.StatusMethodNotAllowed {
		status, err = reachStatus(ctx, http.MethodGet, url)
	}
	switch {
	case err != nil:
		var opErr *net.OpError
		var dnsErr *net.DNSError
		if (errors.As(err, &opErr) && opErr.Op == "dial") || errors.As(err, &dnsErr) {
			return reachNotReachable
		}
		return reachError
	case status == http.StatusOK:
		return reachOn
	default:
		return reachNotReachable
	}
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
