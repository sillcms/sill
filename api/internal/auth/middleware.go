package auth

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	userLocalsKey    = "auth.user"
	tokenLocalsKey   = "auth.token"
	sessionLocalsKey = "auth.session"

	// CSRFHeader must be present on every state-changing request that a cookie
	// authenticates. A custom header was chosen over a double-submit token
	// because browsers only send one cross-origin after a CORS preflight, which
	// this API never grants, and it needs no token state.
	CSRFHeader = "X-CMS-CSRF"
)

// MiddlewareConfig configures how a rotated session token is written back.
type MiddlewareConfig struct {
	SecureCookie bool
	// Passive validates session cookies without advancing last_seen_at, for
	// background streams that must not defeat the session idle timeout.
	Passive bool
	// OnUser, when set, runs once the request is authenticated, before the
	// next handler. The admin API uses it to carry the user in the request
	// context.
	OnUser func(c fiber.Ctx, u *User)
}

func (cfg MiddlewareConfig) authenticated(c fiber.Ctx, u *User) {
	c.Locals(userLocalsKey, u)
	if cfg.OnUser != nil {
		cfg.OnUser(c, u)
	}
}

// Middleware resolves Authorization: Bearer cms_... or, without that header,
// the session cookie to a user and stores the user and token or session in
// c.Locals.
func Middleware(store *Store) fiber.Handler {
	return MiddlewareWithConfig(store, MiddlewareConfig{})
}

// MiddlewareWithConfig is Middleware with the deployment cookie settings.
func MiddlewareWithConfig(store *Store, cfg MiddlewareConfig) fiber.Handler {
	return func(c fiber.Ctx) error {
		plaintext, ok := strings.CutPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ")
		if !ok {
			return sessionAuth(c, store, cfg)
		}
		u, tok, err := store.ResolveToken(c.Context(), plaintext)
		if errors.Is(err, ErrInvalidToken) {
			u, err = store.ResolveOAuthToken(c.Context(), plaintext)
			if errors.Is(err, ErrInvalidToken) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}
			if err == nil {
				cfg.authenticated(c, u)
				return c.Next()
			}
		}
		if err != nil {
			return err
		}
		if u.ReadOnly && !SafeMethod(c.Method()) {
			return fiber.NewError(fiber.StatusForbidden, "this token has read access only")
		}
		cfg.authenticated(c, u)
		c.Locals(tokenLocalsKey, tok)
		return c.Next()
	}
}

// FormMiddleware authenticates a session cookie without requiring the API's
// custom CSRF header. The handler must validate a one-time form token.
func FormMiddleware(store *Store, cfg MiddlewareConfig) fiber.Handler {
	return func(c fiber.Ctx) error {
		return authenticateSession(c, store, cfg)
	}
}

func sessionAuth(c fiber.Ctx, store *Store, cfg MiddlewareConfig) error {
	if c.Cookies(SessionCookieName) == "" {
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	if !SafeMethod(c.Method()) && c.Get(CSRFHeader) == "" {
		return fiber.NewError(fiber.StatusForbidden, "missing "+CSRFHeader+" header")
	}
	return authenticateSession(c, store, cfg)
}

func authenticateSession(c fiber.Ctx, store *Store, cfg MiddlewareConfig) error {
	cookie := c.Cookies(SessionCookieName)
	if cookie == "" {
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	resolve := store.ResolveSession
	if cfg.Passive {
		resolve = store.ResolveSessionPassive
	}
	u, sess, err := resolve(c.Context(), cookie)
	if errors.Is(err, ErrInvalidToken) {
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	if err != nil {
		return err
	}
	if sess.RefreshedToken != "" {
		secure := cfg.SecureCookie || c.Scheme() == "https"
		SetSessionCookie(c, sess.RefreshedToken, sess.ExpiresAt, secure)
		ExpireLegacySessionCookie(c, secure)
	}
	c.Locals(sessionLocalsKey, sess)
	cfg.authenticated(c, u)
	return c.Next()
}

func SafeMethod(method string) bool {
	return method == fiber.MethodGet || method == fiber.MethodHead || method == fiber.MethodOptions
}

func UserFromContext(c fiber.Ctx) (*User, bool) {
	u, ok := c.Locals(userLocalsKey).(*User)
	return u, ok && u != nil
}

func TokenFromContext(c fiber.Ctx) (*Token, bool) {
	tok, ok := c.Locals(tokenLocalsKey).(*Token)
	return tok, ok && tok != nil
}

// Require allows the request through only when the authenticated user's role
// has the capability.
func Require(capability Capability) fiber.Handler {
	return func(c fiber.Ctx) error {
		u, ok := UserFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		if !u.Has(capability) {
			return MissingCapabilityError{Capability: capability}
		}
		return c.Next()
	}
}

// RequireAny allows the request through when the user has at least one of
// the capabilities; the handler then makes the precise per-object check.
func RequireAny(capabilities ...Capability) fiber.Handler {
	return func(c fiber.Ctx) error {
		u, ok := UserFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		for _, capability := range capabilities {
			if u.Has(capability) {
				return c.Next()
			}
		}
		return fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
}

// MissingCapabilityError is the 403 Require returns. Capability names are part
// of the documented role model, so the API may show the missing one to callers.
type MissingCapabilityError struct {
	Capability Capability
}

func (e MissingCapabilityError) Error() string { return "forbidden" }

// Unwrap lets any Fiber error handler answer 403.
func (e MissingCapabilityError) Unwrap() error { return fiber.ErrForbidden }

func SessionFromContext(c fiber.Ctx) (*Session, bool) {
	sess, ok := c.Locals(sessionLocalsKey).(*Session)
	return sess, ok && sess != nil
}
