package httpapi

import (
	"net"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gocms/api/internal/auth"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/sitecache"
)

type networkRefusal struct{ address string }

func (e networkRefusal) Error() string { return "network not allowed" }

func networkPath(raw string) string {
	return strings.ToLower(path.Clean("/" + raw))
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
		}{state, address, netaccess.Check(address, false, state.Rule).NetworkID, source, !d.NetworkAccessOff, untrustedNetworkProxy(c, d)})
	}
	adm.Get(base, manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		state, err := d.NetworkAccessStore.Read(c.Context())
		if err != nil {
			return err
		}
		return view(c, state)
	})
	adm.Put(base, manage, refuseScopedToken, requireSecondStep(d), available, func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type input struct {
			Mode     string                   `json:"mode"`
			Networks []netaccess.NetworkInput `json:"networks"`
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
		trusted := make([]netip.Prefix, 0, len(d.TrustedProxies))
		for _, proxy := range d.TrustedProxies {
			prefix, err := netip.ParsePrefix(proxy.String())
			if err != nil {
				return err
			}
			trusted = append(trusted, prefix)
		}
		state, err := d.NetworkAccessStore.Save(c.Context(), in.Mode, in.Networks, in.Version, u.ID, sitecache.ClientIP(c, d.TrustedProxies), trusted)
		if err != nil {
			return err
		}
		if d.NetworkAccess != nil {
			if err := d.NetworkAccess.Refresh(c.Context()); err != nil {
				return err
			}
		}
		noteAudit(c, auditNote{Action: "network_access.changed", ObjectID: "network-access", ObjectName: state.Mode, Changes: len(state.Networks)})
		return view(c, state)
	})
	adm.Post(base+"/confirm", manage, refuseScopedToken, requireSecondStep(d), available, func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type input struct {
			Version uuid.UUID `json:"version"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		state, err := d.NetworkAccessStore.Confirm(c.Context(), in.Version, sitecache.ClientIP(c, d.TrustedProxies), u.ID)
		if err != nil {
			return err
		}
		if d.NetworkAccess != nil {
			if err := d.NetworkAccess.Refresh(c.Context()); err != nil {
				return err
			}
		}
		noteAudit(c, auditNote{Action: "network_access.confirmed", ObjectID: "network-access", ObjectName: state.Mode, Changes: len(state.Networks)})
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
	adm.Post(base+"/check", manage, refuseScopedToken, available, func(c fiber.Ctx) error {
		type input struct {
			Address string `json:"address"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		state, err := d.NetworkAccessStore.Read(c.Context())
		if err != nil {
			return err
		}
		people, tokens := netaccess.Check(in.Address, false, state.Rule), netaccess.Check(in.Address, true, state.Rule)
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

func networkCovered(method, raw string) bool {
	p := networkPath(raw)
	if method == fiber.MethodPost && fiber.RoutePatternMatch(p, "/api/v1/admin/integrations/email/webhooks/:provider") {
		return false
	}
	return p == "/api/v1/admin" || strings.HasPrefix(p, "/api/v1/admin/") || p == "/mcp" || p == "/oauth/authorize" || p == "/oauth/token"
}

func networkBearerEligible(c fiber.Ctx) bool {
	if !strings.HasPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ") {
		return false
	}
	p := networkPath(c.Path())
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
		rule, ready := d.NetworkAccess.Current()
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !ready {
			return fiber.NewError(fiber.StatusServiceUnavailable, "network access is not ready")
		}
		address := sitecache.ClientIP(c, d.TrustedProxies)
		decision := netaccess.Check(address, networkBearerEligible(c), rule)
		if d.NetworkAccessCounter != nil && (rule.Mode == "watch" || rule.Mode == "on") {
			now := time.Now().UTC()
			if decision.Allowed {
				d.NetworkAccessCounter.Used(decision.NetworkID, now)
			} else {
				d.NetworkAccessCounter.Record(netaccess.Attempt{
					Address: address, Kind: networkAttemptKind(c), Subject: networkAttemptSubject(c, d), At: now, Blocked: rule.Mode == "on",
				})
			}
		}
		if rule.Mode != "on" || decision.Allowed {
			return c.Next()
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

func networkAttemptSubject(c fiber.Ctx, d Deps) string {
	bearer, hasBearer := strings.CutPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ")
	cookie := ""
	if !hasBearer {
		cookie = c.Cookies(auth.SessionCookieName)
	}
	if !hasBearer && cookie == "" {
		return ""
	}
	if allowed, _ := d.NetworkAccessSubjectLookup.Allow("network-access"); !allowed {
		return ""
	}
	if hasBearer {
		if strings.HasPrefix(bearer, auth.TokenPrefix) {
			name, err := d.Auth.TokenNamePassive(c.Context(), bearer)
			if err == nil {
				return name
			}
			return ""
		}
		u, err := d.Auth.ResolveOAuthToken(c.Context(), bearer)
		if err == nil {
			return u.Name
		}
		return ""
	}
	name, err := d.Auth.SessionUserNamePassive(c.Context(), cookie)
	if err == nil {
		return name
	}
	return ""
}
