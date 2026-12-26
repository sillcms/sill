package httpapi

import (
	"errors"
	"html/template"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

func registerOAuthRoutes(app *fiber.App, d Deps) {
	issuer := strings.TrimSuffix(d.SiteURL, "/")
	perIP := auth.NewRateLimiter(30, 15*time.Minute)
	app.Get("/.well-known/oauth-protected-resource", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"resource":              issuer + "/api/v1/admin",
			"authorization_servers": []string{issuer},
			"scopes_supported":      auth.ScopeNames(),
		})
	})
	app.Get("/.well-known/oauth-authorization-server", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"issuer":                                issuer,
			"authorization_endpoint":                issuer + "/oauth/authorize",
			"token_endpoint":                        issuer + "/oauth/token",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"},
			"scopes_supported":                      auth.ScopeNames(),
		})
	})
	limited := func(c fiber.Ctx) error {
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		return c.Next()
	}
	app.Get("/oauth/authorize", limited, auth.FormMiddleware(d.Auth, auth.MiddlewareConfig{SecureCookie: strings.HasPrefix(d.SiteURL, "https://")}), func(c fiber.Ctx) error { return oauthConsent(c, d) })
	app.Post("/oauth/authorize", limited, auth.FormMiddleware(d.Auth, auth.MiddlewareConfig{SecureCookie: strings.HasPrefix(d.SiteURL, "https://")}), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		sess, _ := auth.SessionFromContext(c)
		// Granting an app is a token for u, which an impersonator may not mint.
		if sess.Impersonation != nil {
			return errViewingAs
		}
		scopes := strings.Fields(c.FormValue("scope"))
		if c.FormValue("decision") == "allow" {
			// This check comes before the one-time form state is consumed, so a
			// refused allow can be sent again after the proof.
			if err := secondStepMissing(c, d); err != nil {
				return err
			}
		}
		if err := d.Auth.ConsumeOAuthState(c.Context(), u, sess.ID, c.FormValue("client_id"), c.FormValue("redirect_uri"), scopes, c.FormValue("code_challenge"), c.FormValue("csrf_token")); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
		}
		if c.FormValue("decision") != "allow" {
			return oauthRedirect(c, c.FormValue("redirect_uri"), c.FormValue("state"), "", "access_denied")
		}
		code, err := d.Auth.CreateAuthorizationCode(c.Context(), u, sess.ID, c.FormValue("client_id"), c.FormValue("redirect_uri"), scopes, c.FormValue("code_challenge"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
		}
		if d.Audit != nil {
			clientID := c.FormValue("client_id")
			name, err := d.Auth.OAuthClientName(c.Context(), clientID)
			if err != nil {
				slog.ErrorContext(c.Context(), "read app name for the audit log failed", "event", "audit.app_name_failed", "err", err)
			}
			recordWrite(c, d.Audit, u, audit.Input{Action: "tokens.oauth_grant_create", ObjectKind: "oauth_grant", ObjectID: clientID, ObjectName: name})
		}
		return oauthRedirect(c, c.FormValue("redirect_uri"), c.FormValue("state"), code, "")
	})
	app.Post("/oauth/token", limited, func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set("Pragma", "no-cache")
		var grant auth.OAuthGrant
		var err error
		switch c.FormValue("grant_type") {
		case "authorization_code":
			grant, err = d.Auth.ExchangeAuthorizationCode(c.Context(), c.FormValue("code"), c.FormValue("client_id"), c.FormValue("redirect_uri"), c.FormValue("code_verifier"))
		case "refresh_token":
			grant, err = d.Auth.RotateRefreshToken(c.Context(), c.FormValue("refresh_token"), c.FormValue("client_id"))
		default:
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unsupported_grant_type"})
		}
		if errors.Is(err, auth.ErrInvalidToken) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_grant"})
		}
		if err != nil {
			slog.ErrorContext(c.Context(), "oauth token request failed", "event", "oauth.token_failed", "grant_type", c.FormValue("grant_type"), "request_id", ensureRequestID(c), "err", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "server_error"})
		}
		return c.JSON(fiber.Map{
			"access_token": grant.AccessToken, "refresh_token": grant.RefreshToken,
			"token_type": "Bearer", "expires_in": grant.ExpiresIn, "scope": strings.Join(grant.Scopes, " "),
		})
	})
}

var consentPage = template.Must(template.New("oauth-consent").Parse(`<!doctype html><html><body><main><h1>Authorize {{.ClientName}}</h1><p>Redirect host: {{.RedirectHost}}</p><p>Requested scopes: {{.Scope}}</p><form method="post"><input type="hidden" name="client_id" value="{{.ClientID}}"><input type="hidden" name="redirect_uri" value="{{.RedirectURI}}"><input type="hidden" name="scope" value="{{.Scope}}"><input type="hidden" name="state" value="{{.State}}"><input type="hidden" name="code_challenge" value="{{.Challenge}}"><input type="hidden" name="csrf_token" value="{{.CSRFToken}}">{{if .NeedsProof}}<p>Before allowing this app, open <a href="{{.ProofURL}}">Account security</a>, choose “Confirm it’s you”, then reload this page.</p>{{else}}<button name="decision" value="allow">Allow</button>{{end}}<button name="decision" value="deny">Deny</button></form></main></body></html>`))

func oauthConsent(c fiber.Ctx, d Deps) error {
	if c.Query("response_type") != "code" || c.Query("code_challenge_method") != "S256" || c.Query("state") == "" {
		return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
	}
	u, _ := auth.UserFromContext(c)
	sess, _ := auth.SessionFromContext(c)
	csrf, err := d.Auth.BeginOAuthAuthorization(c.Context(), u, sess.ID, c.Query("client_id"), c.Query("redirect_uri"), strings.Fields(c.Query("scope")), c.Query("code_challenge"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
	}
	clientName, err := d.Auth.OAuthClientName(c.Context(), c.Query("client_id"))
	if err != nil {
		return err
	}
	redirect, err := url.Parse(c.Query("redirect_uri"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
	}
	c.Set("X-Frame-Options", "DENY")
	c.Set("Content-Security-Policy", "frame-ancestors 'none'")
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	needsProof := false
	if err := secondStepMissing(c, d); err != nil {
		if !errors.Is(err, errSecondStepRequired) {
			return err
		}
		needsProof = true
	}
	return consentPage.Execute(c.Response().BodyWriter(), struct {
		ClientID, ClientName, RedirectURI, RedirectHost, Scope, State, Challenge, CSRFToken string
		NeedsProof                                                                          bool
		ProofURL                                                                            string
	}{c.Query("client_id"), clientName, c.Query("redirect_uri"), redirect.Host, c.Query("scope"), c.Query("state"), c.Query("code_challenge"), csrf,
		needsProof, strings.TrimRight(d.Auth.AdminURL, "/") + "/account/security?proof=second-step"})
}

func oauthRedirect(c fiber.Ctx, redirectURI, state, code, oauthError string) error {
	target, err := url.Parse(redirectURI)
	if err != nil || !target.IsAbs() || (target.Scheme != "https" && target.Scheme != "http") {
		return fiber.NewError(fiber.StatusBadRequest, "invalid authorization request")
	}
	query := target.Query()
	query.Set("state", state)
	if oauthError != "" {
		query.Set("error", oauthError)
	} else {
		query.Set("code", code)
	}
	target.RawQuery = query.Encode()
	return c.Redirect().To(target.String())
}
