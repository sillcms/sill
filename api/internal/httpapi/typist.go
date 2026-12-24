package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// typistHeader names the user who typed what a save carries: their id, and
// "/" plus the administrator's id when an administrator typed it while viewing
// as that user. Browser tabs share one session cookie, so a page can still hold
// one user's text after another signs in.
const typistHeader = "X-CMS-User"

var errUserChanged = errors.New("typed as another user")

// requireTypist refuses a request whose typistHeader names anyone but the
// caller. A client that sends none is not checked.
func requireTypist(c fiber.Ctx) error {
	typist := c.Get(typistHeader)
	if typist == "" {
		return nil
	}
	u, _ := auth.UserFromContext(c)
	caller := u.ID.String()
	if sess, ok := auth.SessionFromContext(c); ok && sess.Impersonation != nil {
		caller += "/" + sess.Impersonation.AdministratorID.String()
	}
	if typist != caller {
		return errUserChanged
	}
	return nil
}
