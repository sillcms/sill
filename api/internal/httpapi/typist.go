package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// typistHeader names the user whose page sent the request: their id, and
// "/" plus the administrator's id when an administrator sends it while viewing
// as that user. Browser tabs share one session cookie, so a page can still hold
// one user's text after another signs in.
const typistHeader = "X-CMS-User"

var errUserChanged = errors.New("typed as another user")

// requireTypist refuses a request whose typistHeader names anyone but the
// caller. A client that sends none is not checked. Signing out is always
// allowed: it saves nothing, and a page that can't do it leaves the session of
// whoever signed in since open.
func requireTypist(c fiber.Ctx) error {
	u, _ := auth.UserFromContext(c)
	sess, _ := auth.SessionFromContext(c)
	signOut := c.Method() == fiber.MethodDelete && c.Path() == "/api/v1/admin/session"
	if !signOut && !typedBy(c, u, sess) {
		return errUserChanged
	}
	return c.Next()
}

// typedBy reports whether the request's typistHeader names u in sess, or is
// absent. sess is nil for a token.
func typedBy(c fiber.Ctx, u *auth.User, sess *auth.Session) bool {
	typist := c.Get(typistHeader)
	caller := u.ID.String()
	if sess != nil && sess.Impersonation != nil {
		caller += "/" + sess.Impersonation.AdministratorID.String()
	}
	return typist == "" || typist == caller
}
