package httpapi

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/logging"
	"gocms/api/internal/sitecache"
)

const oidcCookiePath = "/api/v1/admin/session/oidc"

// registerOIDCRoutes adds single sign-on. Start and callback are browser
// navigations, not API calls. Start answers an unsafe return target with a
// Problem; other start and callback failures redirect to the admin sign-in
// page with a reason code in ?sso=.
func registerOIDCRoutes(app *fiber.App, d Deps) {
	perIP := auth.NewRateLimiter(30, 15*time.Minute)

	app.Get("/api/v1/admin/session/oidc", func(c fiber.Ctx) error {
		providers := d.Auth.OIDCProviders()
		return sendData(c, fiber.StatusOK, fiber.Map{"enabled": len(providers) > 0, "name": d.Auth.OIDCProviderName(), "providers": providers})
	})

	app.Get("/api/v1/admin/session/oidc/start", func(c fiber.Ctx) error {
		providerKey := c.Query("provider")
		if providerKey == "" {
			providerKey = auth.OIDCMainProviderKey
		}
		if _, ok := d.Auth.OIDCProvider(providerKey); !ok {
			return fiber.ErrNotFound
		}
		fail := func(reason string) error {
			return c.Redirect().Status(fiber.StatusSeeOther).To(d.Auth.OIDCLoginURL() + "?sso=" + url.QueryEscape(reason))
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return fail("rate_limited")
		}
		// Only the sign-in page may ask to be kept: a link elsewhere would choose for
		// the person who follows it. Browsers leave the header out on plain HTTP.
		site := c.Get("Sec-Fetch-Site")
		keep := c.Query("keep_signed_in") == "true" && (site == "" || site == "same-origin")
		start, err := d.Auth.StartOIDCSignInForProvider(c.Context(), providerKey, c.Query("redirect"), keep)
		if _, unsafe := errors.AsType[auth.ValidationError](err); unsafe {
			return err
		}
		if err != nil {
			return fail(oidcFailureReason(c, err))
		}
		setOIDCBindingCookie(c, d, start.Binding)
		return c.Redirect().Status(fiber.StatusSeeOther).To(start.URL)
	})

	handleOIDCCallback := func(c fiber.Ctx, providerKey string) error {
		if _, ok := d.Auth.OIDCProvider(providerKey); !ok {
			return fiber.ErrNotFound
		}
		loginURL := d.Auth.OIDCLoginURL()
		binding := c.Cookies(auth.OIDCBindingCookieName)
		// The limit comes before the state is looked up. Past it, a connect returns
		// to the sign-in page too.
		limited := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))) != nil
		var connecting, otherProvider bool
		if !limited {
			connecting, otherProvider = d.Auth.OIDCStateKind(c.Context(), providerKey, c.Query("state"))
		}
		// A sign-in started at another provider can still finish there, and past
		// the limit nothing was looked up, so both keep the binding.
		if !limited && !otherProvider {
			c.Cookie(&fiber.Cookie{
				Name:     auth.OIDCBindingCookieName,
				Path:     oidcCookiePath,
				Expires:  time.Unix(0, 0),
				HTTPOnly: true,
				Secure:   secureSessionCookie(c, d),
				SameSite: fiber.CookieSameSiteLaxMode,
			})
		}
		fail := func(reason string) error {
			if connecting {
				return c.Redirect().Status(fiber.StatusSeeOther).To(withOIDCNotice(strings.TrimSuffix(loginURL, "/login")+"/account/security", reason))
			}
			return c.Redirect().Status(fiber.StatusSeeOther).To(loginURL + "?sso=" + url.QueryEscape(reason))
		}
		providerError := c.Query("error")
		if providerError == "access_denied" {
			return fail("cancelled")
		}
		if limited {
			return fail("rate_limited")
		}
		if providerError != "" {
			logging.FromContext(c.Context()).WarnContext(c.Context(), "single sign-on provider returned an error",
				"event", "auth.oidc.provider_error", "provider_key", providerKey, "code", providerError[:min(len(providerError), 100)])
			return fail("failed")
		}
		currentSessionID := uuid.Nil
		if cookie := c.Cookies(auth.SessionCookieName); cookie != "" {
			if _, sess, err := d.Auth.ResolveSessionPassive(c.Context(), cookie); err == nil {
				currentSessionID = sess.ID
			}
		}
		result, err := d.Auth.FinishOIDCCallbackForProvider(c.Context(), providerKey, c.Query("state"), binding, c.Query("code"), currentSessionID, loginMetadata(c, d))
		if err != nil {
			return fail(oidcFailureReason(c, err))
		}
		if result.Connect != nil {
			connected := result.Connect
			if connected.Changed {
				recordWrite(c, d.Audit, &connected.User, audit.Input{
					Action: "users.identity_connect", ObjectKind: "identity", ObjectID: connected.IdentityID.String(), ObjectName: identityAuditName(connected.AccountName(), connected.Provider), Changes: 1,
				})
			}
			notice := "connected"
			if !connected.Changed {
				notice = "unchanged"
			}
			return c.Redirect().Status(fiber.StatusSeeOther).To(withOIDCNotice(connected.ReturnTo, notice))
		}
		signin := result.SignIn
		setSessionCookie(c, d, signin.SessionToken, signin.ExpiresAt)
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		if signin.SecondFactor != "" {
			return c.Redirect().Status(fiber.StatusSeeOther).To(d.Auth.OIDCTwoFactorURL(signin.ReturnTo, signin.LoginResult))
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To(signin.ReturnTo)
	}

	app.Get("/api/v1/admin/session/oidc/callback", func(c fiber.Ctx) error {
		return handleOIDCCallback(c, auth.OIDCMainProviderKey)
	})
	app.Get("/api/v1/admin/session/oidc/callback/:key", func(c fiber.Ctx) error {
		key := c.Params("key")
		if key == auth.OIDCMainProviderKey {
			return fiber.ErrNotFound
		}
		return handleOIDCCallback(c, key)
	})
}

// setOIDCBindingCookie ties a started sign-in to this browser until the
// callback.
func setOIDCBindingCookie(c fiber.Ctx, d Deps, binding string) {
	c.Cookie(&fiber.Cookie{
		Name:     auth.OIDCBindingCookieName,
		Value:    binding,
		Path:     oidcCookiePath,
		MaxAge:   int(auth.OIDCStateLifetime.Seconds()),
		HTTPOnly: true,
		Secure:   secureSessionCookie(c, d),
		// Lax, so the cookie comes back on the provider's top-level
		// redirect to the callback.
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

func withOIDCNotice(target, notice string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := u.Query()
	q.Set("identity", notice)
	u.RawQuery = q.Encode()
	return u.String()
}

// oidcFailureReason maps a callback error to the code the sign-in page
// explains. Errors that are not the visitor's doing are logged here, because
// the callback answers with a redirect instead of returning the error.
func oidcFailureReason(c fiber.Ctx, err error) string {
	if refusal, ok := errors.AsType[*auth.OIDCRefusal](err); ok {
		return refusal.Reason
	}
	switch {
	case errors.Is(err, auth.ErrOIDCState):
		return "expired"
	case errors.Is(err, auth.ErrAccountLocked):
		return "locked"
	case errors.Is(err, auth.ErrOIDCToken):
		logging.FromContext(c.Context()).WarnContext(c.Context(), "single sign-on response rejected", "event", "auth.oidc.rejected", "err", err)
		return "failed"
	}
	logging.FromContext(c.Context()).ErrorContext(c.Context(), "single sign-on failed", "event", "auth.oidc.failed", "err", err)
	return "failed"
}

// oidcSettings is the Security screen's single sign-on section: the provider
// from the server configuration, read-only, and the editable policy.
type oidcSettings struct {
	Provider  string                   `json:"provider"`
	Users     int                      `json:"users"`
	Providers []auth.OIDCProviderUsage `json:"providers"`
	auth.OIDCPolicy
}

func registerOIDCPolicyRoutes(adm fiber.Router, d Deps) {
	adm.Get("/security/oidc-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		p, err := d.Auth.GetOIDCPolicy(c.Context())
		if err != nil {
			return err
		}
		providers, err := d.Auth.ListOIDCProviderUsage(c.Context())
		if err != nil {
			return err
		}
		users := 0
		for _, provider := range providers {
			if provider.Key == auth.OIDCMainProviderKey {
				users = provider.Users
			}
		}
		return sendData(c, fiber.StatusOK, oidcSettings{Provider: d.Auth.OIDCProviderName(), Users: users, Providers: providers, OIDCPolicy: p})
	})
	adm.Put("/security/oidc-policy", auth.Require(auth.CapSettingsManage), refuseScopedSettings, requireSecondStep(d), func(c fiber.Ctx) error {
		type oidcPolicyInput struct {
			AllowedDomains    []string  `json:"allowed_domains"`
			DefaultRole       auth.Role `json:"default_role"`
			InviteOnly        bool      `json:"invite_only"`
			LinkVerifiedEmail bool      `json:"link_verified_email"`
		}
		in, err := bindBody[oidcPolicyInput](c)
		if err != nil {
			return err
		}
		p, err := d.Auth.PutOIDCPolicy(c.Context(), auth.OIDCPolicy{
			AllowedDomains:    in.AllowedDomains,
			DefaultRole:       in.DefaultRole,
			InviteOnly:        in.InviteOnly,
			LinkVerifiedEmail: in.LinkVerifiedEmail,
		})
		if err != nil {
			return err
		}
		providers, err := d.Auth.ListOIDCProviderUsage(c.Context())
		if err != nil {
			return err
		}
		users := 0
		for _, provider := range providers {
			if provider.Key == auth.OIDCMainProviderKey {
				users = provider.Users
			}
		}
		return sendData(c, fiber.StatusOK, oidcSettings{Provider: d.Auth.OIDCProviderName(), Users: users, Providers: providers, OIDCPolicy: p})
	})
}
