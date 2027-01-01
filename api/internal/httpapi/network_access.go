package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gocms/api/internal/auth"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/sitecache"
)

type networkRefusal struct{ address string }

func (e networkRefusal) Error() string { return "network not allowed" }

func networkPath(raw string) string {
	return netaccess.PathKey(raw)
}

var errNetworkAccessConfigured = errors.New("network access is set in the server's configuration")

var (
	errGatewayRequired    = errors.New("a sign-in gateway pass is required")
	errGatewayUnavailable = errors.New("sign-in gateway keys are unavailable")
)

type gatewayPassMissing struct{ reason string }

func (e gatewayPassMissing) Error() string {
	return "a valid pass for the new sign-in gateway settings is required"
}

func requireGatewayPass(c fiber.Ctx, d Deps, settings netaccess.Gateway) error {
	if settings.Mode != "on" {
		return nil
	}
	result := gateway.Result{Reason: "keys_unavailable"}
	if d.NetworkGateway != nil {
		result = d.NetworkGateway.Check(c.Context(), gateway.Settings{Provider: settings.Provider, TeamDomain: settings.TeamDomain, Audience: settings.Audience}, sitecache.GatewayPassValues(c, settings.Provider))
	}
	if !result.Passed {
		return gatewayPassMissing{reason: result.Reason}
	}
	return nil
}

func configuredNetworkAccess(d Deps) (netaccess.Rule, bool) {
	if d.NetworkAccess == nil || !d.NetworkAccess.Configured() {
		return netaccess.Rule{}, false
	}
	rule, ready := d.NetworkAccess.Current()
	return rule, ready
}

func readNetworkAccessState(c fiber.Ctx, d Deps) (netaccess.State, error) {
	if rule, ok := configuredNetworkAccess(d); ok {
		return netaccess.State{Rule: rule}, nil
	}
	return d.NetworkAccessStore.ReadSettled(c.Context())
}

func registerNetworkAccessRoutes(adm fiber.Router, d Deps) {
	const base = "/security/network-access"
	manage := auth.Require(auth.CapSettingsManage)
	available := func(c fiber.Ctx) error {
		if d.NetworkAccessStore == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "network access is not ready")
		}
		return c.Next()
	}
	view := func(c fiber.Ctx, state netaccess.State) error {
		address := sitecache.ClientIP(c, d.TrustedProxies)
		source := "admin"
		if _, configured := configuredNetworkAccess(d); configured {
			source = "configuration"
		}
		if d.NetworkAccessOff {
			source = "environment"
		}
		return sendData(c, fiber.StatusOK, struct {
			netaccess.State
			Address string `json:"address"`
			Network string `json:"network"`
			Source  string `json:"source"`
			Applied bool   `json:"applied"`
			Proxy   string `json:"proxy,omitempty"`
		}{state, address, sitecache.CheckNetwork(address, d.TrustedProxies, networkBearerEligible(c), state.Rule).NetworkID, source, !d.NetworkAccessOff, untrustedNetworkProxy(c, d)})
	}
	// The change is already committed, so a failed read here must not turn it
	// into an error without an audit entry. The listener reads it again.
	follow := func(c fiber.Ctx) {
		if d.NetworkAccess == nil {
			return
		}
		ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
		defer cancel()
		if err := d.NetworkAccess.Refresh(ctx); err != nil {
			slog.WarnContext(c.Context(), "the changed network rule applies here after the next read", "event", "network_access.refresh_failed", "err", err)
		}
	}
	adm.Get(base, manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		state, err := readNetworkAccessState(c, d)
		if err != nil {
			return err
		}
		return view(c, state)
	})
	// Each new team name makes Sill fetch keys from another address.
	gatewayChecks := auth.NewRateLimiter(10, 10*time.Minute)
	refuseGatewayCheck := func(c fiber.Ctx) error {
		decision := gatewayChecks.Decide(byUser(c))
		setRateLimitHeaders(c, gatewayChecks.Max, decision)
		if !decision.Allowed {
			return refuseRateLimited(c, decision.RetryAfter, "too many sign-in gateway checks")
		}
		return nil
	}
	adm.Put(base, manage, refuseScopedToken, requireSecondStep(d), available, func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		if _, configured := configuredNetworkAccess(d); configured {
			return errNetworkAccessConfigured
		}
		type input struct {
			Mode     string                   `json:"mode"`
			Networks []netaccess.NetworkInput `json:"networks"`
			Gateway  *netaccess.Gateway       `json:"gateway"`
			Version  uuid.UUID                `json:"version"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		if in.Mode == "on" || in.Mode == "watch" {
			if proxy := untrustedNetworkProxy(c, d); proxy != "" {
				return networkProxyRefusal{proxy}
			}
		}
		trusted, err := networkProxyPrefixes(d.TrustedProxies)
		if err != nil {
			return err
		}
		current, err := d.NetworkAccessStore.ReadSettled(c.Context())
		if err != nil {
			return err
		}
		gatewaySettings := current.Gateway
		if in.Gateway != nil {
			valid, err := netaccess.ValidateGateway(*in.Gateway)
			if err != nil {
				return err
			}
			gatewaySettings = valid
		}
		if gatewaySettings.Provider != "" && !gatewaySettings.SameApplication(current.Gateway) {
			if err := refuseGatewayCheck(c); err != nil {
				return err
			}
		}
		if err := requireGatewayPass(c, d, gatewaySettings); err != nil {
			return err
		}
		save := d.NetworkAccessStore.SaveWithGateway
		if d.NetworkAccessOff {
			save = d.NetworkAccessStore.SaveUnappliedWithGateway
		}
		state, err := save(c.Context(), in.Mode, in.Networks, in.Gateway, in.Version, u.ID, sitecache.ClientIP(c, d.TrustedProxies), trusted)
		if err != nil {
			return err
		}
		follow(c)
		noteAudit(c, auditNote{Action: "network_access.changed", ObjectID: "network-access", ObjectName: state.AuditName(), Changes: len(state.Networks)})
		return view(c, state)
	})
	adm.Post(base+"/confirm", manage, refuseScopedToken, requireSecondStep(d), available, func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		if _, configured := configuredNetworkAccess(d); configured {
			return errNetworkAccessConfigured
		}
		type input struct {
			Version uuid.UUID `json:"version"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		trusted, err := networkProxyPrefixes(d.TrustedProxies)
		if err != nil {
			return err
		}
		current, err := d.NetworkAccessStore.Read(c.Context())
		if err != nil {
			return err
		}
		if current.Version == in.Version {
			if err := requireGatewayPass(c, d, current.Gateway); err != nil {
				return err
			}
		}
		state, err := d.NetworkAccessStore.Confirm(c.Context(), in.Version, sitecache.ClientIP(c, d.TrustedProxies), u.ID, trusted)
		if err != nil {
			return err
		}
		follow(c)
		noteAudit(c, auditNote{Action: "network_access.confirmed", ObjectID: "network-access", ObjectName: state.AuditName(), Changes: len(state.Networks)})
		return view(c, state)
	})
	adm.Get(base+"/blocked", manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		rows, err := d.NetworkAccessStore.ListAttempts(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, rows)
	})
	adm.Post(base+"/gateway/check", manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		type input struct {
			Provider   string `json:"provider"`
			TeamDomain string `json:"team_domain"`
			Audience   string `json:"audience"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		settings, err := netaccess.ValidateGateway(netaccess.Gateway{Mode: "on", Provider: in.Provider, TeamDomain: in.TeamDomain, Audience: in.Audience})
		if err != nil {
			return err
		}
		if err := refuseGatewayCheck(c); err != nil {
			return err
		}
		result := gateway.Result{Reason: "keys_unavailable"}
		if d.NetworkGateway != nil {
			result = d.NetworkGateway.Check(c.Context(), gateway.Settings{Provider: settings.Provider, TeamDomain: settings.TeamDomain, Audience: settings.Audience}, sitecache.GatewayPassValues(c, settings.Provider))
		}
		subject := ""
		if result.Passed {
			subject = result.Subject
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return sendData(c, fiber.StatusOK, fiber.Map{"passed": result.Passed, "reason": result.Reason, "subject": subject})
	})
	adm.Post(base+"/check", manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		type input struct {
			Address string `json:"address"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		state, err := readNetworkAccessState(c, d)
		if err != nil {
			return err
		}
		people, tokens := sitecache.CheckNetwork(in.Address, d.TrustedProxies, false, state.Rule), sitecache.CheckNetwork(in.Address, d.TrustedProxies, true, state.Rule)
		return sendData(c, fiber.StatusOK, fiber.Map{"allowed_for_people": people.Allowed, "allowed_for_tokens": tokens.Allowed, "network": tokens.NetworkID})
	})
}

type networkProxyRefusal struct{ proxy string }

func (e networkProxyRefusal) Error() string { return "proxy is not trusted" }

func untrustedNetworkProxy(c fiber.Ctx, d Deps) string {
	if len(c.Request().Header.PeekAll("X-Forwarded-For")) == 0 && len(c.Request().Header.PeekAll("Forwarded")) == 0 {
		return ""
	}
	peer := net.ParseIP(c.IP())
	for _, proxy := range d.TrustedProxies {
		if proxy.Contains(peer) {
			return ""
		}
	}
	return c.IP()
}

type networkException struct {
	method string
	path   string
	prefix bool
	reason string
}

// networkExceptions is every path left outside the rule, with the reason it
// must stay reachable. The public paths are outside the covered prefixes
// already; naming them here keeps a new overlapping route from hiding the choice.
var networkExceptions = []networkException{
	{path: "/healthz", reason: "a container runner must still see that the process lives"},
	{path: "/readyz", reason: "a container runner must still see whether the database is reachable"},
	{path: "/api/public/v1", prefix: true, reason: "visitors use the public API from every network"},
	{path: "/api/internal/", prefix: true, reason: "visitor comment forms and the front door's internal calls use them"},
	{path: "/.well-known/oauth-protected-resource", reason: "OAuth clients must discover the resource metadata before they know a network"},
	{path: "/.well-known/oauth-authorization-server", reason: "OAuth clients must discover the authorization metadata before they know a network"},
	{path: "/api/v1/openapi.json", reason: "the public API description carries no account data"},
	{method: fiber.MethodPost, path: "/api/v1/admin/integrations/email/webhooks/:provider", reason: "mail providers cannot join a private network; their signature proves the report"},
}

// networkExcepted compares the path as the router does: only ASCII letters are
// lower-cased, and doubled slashes stay. The router sends any other spelling to
// the admin group, which reads credentials.
func networkExcepted(method, raw string) bool {
	p := strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, raw)
	for _, exception := range networkExceptions {
		if exception.method != "" && method != exception.method {
			continue
		}
		if exception.prefix {
			base := strings.TrimSuffix(exception.path, "/")
			if p == base || strings.HasPrefix(p, base+"/") {
				return true
			}
			continue
		}
		if strings.Contains(exception.path, "/:") {
			if fiber.RoutePatternMatch(p, exception.path) {
				return true
			}
			continue
		}
		if p == exception.path {
			return true
		}
	}
	return false
}

func networkCovered(method, raw string) bool {
	if networkExcepted(method, raw) {
		return false
	}
	p := networkPath(raw)
	return p == "/api/v1/admin" || strings.HasPrefix(p, "/api/v1/admin/") || p == "/mcp" || p == "/oauth/authorize" || p == "/oauth/token"
}

// networkBearerEligible reports whether a network for tokens may admit c.
func networkBearerEligible(c fiber.Ctx) bool {
	p := networkPath(c.Path())
	if p == "/oauth/token" {
		// A program's request: its secret is in the body, not in a header.
		return true
	}
	if !strings.HasPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ") {
		return false
	}
	if p == "/oauth/authorize" || p == "/api/v1/admin/email-change/confirm" {
		return false
	}
	for _, prefix := range []string{"/api/v1/admin/session", "/api/v1/admin/password-reset", "/api/v1/admin/invite"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return p == "/api/v1/admin/session/expiry" && c.Method() == fiber.MethodGet
		}
	}
	return true
}

func networkAccess(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		if d.NetworkAccess == nil || d.NetworkAccessOff || !networkCovered(c.Method(), c.Path()) {
			return c.Next()
		}
		if sitecache.NetworkChecked(c, d.NetworkKey) {
			p := networkPath(c.Path())
			if p == "/oauth/authorize" || p == "/oauth/token" {
				return c.Next()
			}
		}
		rule, ready := d.NetworkAccess.Current()
		if !ready {
			c.Set(fiber.HeaderCacheControl, "no-store")
			return fiber.NewError(fiber.StatusServiceUnavailable, "network access is not ready")
		}
		address := sitecache.ClientIP(c, d.TrustedProxies)
		decision := sitecache.CheckNetworkAndGateway(c.Context(), address, d.TrustedProxies, networkBearerEligible(c), rule, d.NetworkGateway, sitecache.GatewayPassValues(c, rule.Gateway.Provider))
		now := time.Now().UTC()
		subject := ""
		if decision.NetworkDenied || decision.GatewayDenied {
			subject = d.NetworkAccessSubjects.Name(c.Context(), address, c.Get(fiber.HeaderAuthorization), c.Cookies(auth.SessionCookieName))
		}
		sitecache.RecordAccessAttempt(d.NetworkAccessCounter, d.NetworkAccess.Configured(), rule, decision, address, networkAttemptKind(c), subject, now)
		if decision.Allowed() {
			return c.Next()
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		if decision.Refusal == "gateway" {
			slog.DebugContext(c.Context(), "sign-in gateway pass refused", "event", "netaccess.gateway_pass_refused", "reason", decision.Gateway.Reason)
			if networkPath(c.Path()) == "/oauth/authorize" {
				status, page := sitecache.GatewayRefusalPage(decision.GatewayUnavailable())
				c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
				return c.Status(status).SendString(page)
			}
			if decision.GatewayUnavailable() {
				return errGatewayUnavailable
			}
			return errGatewayRequired
		}
		if networkPath(c.Path()) == "/oauth/authorize" {
			c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
			return c.Status(fiber.StatusForbidden).SendString("<!doctype html><html lang=\"en\"><title>Network not allowed</title><h1>Network not allowed</h1><p>Connect to an allowed network to continue.</p></html>")
		}
		return networkRefusal{address: address}
	}
}

func networkAttemptKind(c fiber.Ctx) string {
	p := networkPath(c.Path())
	if p == "/mcp" {
		return "mcp"
	}
	if p == "/oauth/authorize" || p == "/oauth/token" {
		return "oauth"
	}
	for _, prefix := range []string{"/api/v1/admin/password-reset", "/api/v1/admin/invite", "/api/v1/admin/session/oidc"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return "sign_in"
		}
	}
	if p == "/api/v1/admin/session" || strings.HasPrefix(p, "/api/v1/admin/session/passkey/") || p == "/api/v1/admin/session/two-factor" {
		return "sign_in"
	}
	if strings.HasPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ") {
		return "token"
	}
	return "admin"
}

func networkProxyPrefixes(proxies []*net.IPNet) ([]netip.Prefix, error) {
	trusted := make([]netip.Prefix, 0, len(proxies))
	for _, proxy := range proxies {
		prefix, err := netip.ParsePrefix(proxy.String())
		if err != nil {
			return nil, err
		}
		trusted = append(trusted, prefix)
	}
	return trusted, nil
}
