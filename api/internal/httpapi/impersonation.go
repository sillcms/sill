package httpapi

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/logging"
)

// registerImpersonationRoutes lets an administrator view the admin as
// another user (https://github.com/sillcms/sill/issues/691). Start, end and
// the list are a person's acts at the admin, so a token gets 403.
func registerImpersonationRoutes(adm fiber.Router, d Deps) {
	adm.Post("/users/:id/impersonate", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		admin, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		if admin.Role != auth.RoleAdministrator {
			return fiber.NewError(fiber.StatusForbidden, "only administrators can view as another user")
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type startInput struct {
			Reason string `json:"reason"`
		}
		in, err := bindBody[startInput](c)
		if err != nil {
			return err
		}
		sess, _ := auth.SessionFromContext(c)
		imp, err := d.Auth.StartImpersonation(c.Context(), admin, sess.ID, id, in.Reason)
		if errors.Is(err, auth.ErrInvalidToken) {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "impersonation started", "event", "auth.impersonation_started",
			"impersonation_id", imp.ID, "administrator_id", imp.AdministratorID, "target_id", imp.TargetID)
		return sendData(c, fiber.StatusCreated, imp)
	})
	// While impersonating, the caller is the target, who lacks users:manage;
	// only a session an administrator switched can end here.
	adm.Delete("/impersonation", func(c fiber.Ctx) error {
		if _, err := sessionCookieUser(c); err != nil {
			return err
		}
		sess, _ := auth.SessionFromContext(c)
		if sess.Impersonation == nil {
			return fiber.NewError(fiber.StatusNotFound, "this session is not viewing as another user")
		}
		imp, err := d.Auth.EndImpersonation(c.Context(), sess.ID, auth.ImpersonationEndExit)
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "impersonation ended", "event", "auth.impersonation_ended",
			"impersonation_id", imp.ID, "administrator_id", imp.AdministratorID, "target_id", imp.TargetID, "cause", imp.EndCause)
		return sendData(c, fiber.StatusOK, imp)
	})
	adm.Get("/impersonations", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		if _, err := sessionCookieUser(c); err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Auth.ListImpersonations(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
}

// refuseDuringImpersonation stops an administrator who is viewing as another
// user from changing that user's sign-in: password, two-step, passkeys,
// tokens, email, profile, sessions, preferences and notifications, and from starting a further
// impersonation. Signing out (DELETE /session) still works and ends it.
func refuseDuringImpersonation(c fiber.Ctx) error {
	sess, ok := auth.SessionFromContext(c)
	if !ok || sess.Impersonation == nil || auth.SafeMethod(c.Method()) {
		return c.Next()
	}
	if writeRefusedDuringImpersonation(c.Method(), c.Path()) {
		return errViewingAs
	}
	return c.Next()
}

var errViewingAs = fiber.NewError(fiber.StatusForbidden, "not allowed while viewing as another user")

// writeRefusedDuringImpersonation refuses every write in the authenticated
// admin surface that is not explicitly allowed while viewing as another user. Routing
// ignores case and a trailing slash, so the check does too.
func writeRefusedDuringImpersonation(method, path string) bool {
	p := strings.TrimSuffix(strings.ToLower(path), "/")
	p, ok := strings.CutPrefix(p, "/api/v1/admin")
	if !ok {
		return false
	}
	if impersonationWriteAllowlist[method+" "+p] {
		return false
	}
	for _, prefix := range impersonationWriteAllowedPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return false
		}
	}
	return true
}

// The acts viewing as another user may still make. Signing out and Exit end
// the impersonation; the content and site writes are the work the target's
// role is being checked for. Their own capability checks still apply.
var impersonationWriteAllowlist = map[string]bool{
	fiber.MethodDelete + " /session":       true,
	fiber.MethodDelete + " /impersonation": true,
	fiber.MethodPost + " /password-check":  true,
}

var impersonationWriteAllowedPrefixes = []string{
	"/cache",
	"/deploys",
	"/entries",
	"/media",
	"/menus",
	"/not-found",
	"/redirects",
	"/releases",
	"/terms",
}
