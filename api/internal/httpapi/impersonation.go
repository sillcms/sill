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
// tokens, email, profile, sessions, preferences, saved views and notifications,
// and from starting a further impersonation. Signing out (DELETE /session) still
// works and ends it.
func refuseDuringImpersonation(c fiber.Ctx) error {
	sess, ok := auth.SessionFromContext(c)
	if !ok || sess.Impersonation == nil || auth.SafeMethod(c.Method()) {
		return c.Next()
	}
	if accountWriteRoute(c.Method(), c.Path()) {
		return errViewingAs
	}
	return c.Next()
}

var errViewingAs = fiber.NewError(fiber.StatusForbidden, "not allowed while viewing as another user")

// accountWriteRoute reports whether a write to path changes how a user signs
// in, who they are or how their own admin looks. Routing ignores case and a
// trailing slash, so the check does too.
func accountWriteRoute(method, path string) bool {
	p := strings.TrimSuffix(strings.ToLower(path), "/")
	p, ok := strings.CutPrefix(p, "/api/v1/admin")
	if !ok {
		return false
	}
	if p == "/session" {
		return method != fiber.MethodDelete
	}
	for _, prefix := range []string{"/session/", "/sessions", "/security/", "/tokens", "/users/tokens", "/oauth/grants", "/entry-views"} {
		if p == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	// The target's own preferences and notifications: viewing as them must not
	// change what they see or are sent.
	switch p {
	case "/me/preferences", "/me/notification-preferences", "/notifications":
		return true
	}
	return strings.HasPrefix(p, "/users/") && (strings.HasSuffix(p, "/impersonate") || strings.HasSuffix(p, "/tokens"))
}
