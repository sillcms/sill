package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerRoleRoutes serves the roles of the site. A scoped token may change
// them, but the store refuses it a capability that it does not have itself.
func registerRoleRoutes(adm fiber.Router, d Deps) {
	manage := auth.Require(auth.CapUsersManage)
	keyParam := func(c fiber.Ctx) (auth.Role, error) {
		key, err := auth.ParseRole(c.Params("key"))
		if err != nil {
			return "", auth.ErrRoleNotFound
		}
		return key, nil
	}
	// The list has no pages: a site has at most 100 roles, and every picker
	// needs all of them.
	adm.Get("/roles", manage, func(c fiber.Ctx) error {
		roles, err := d.Auth.ListRoles(c.Context())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": roles, "assignable": auth.CustomRoleCapabilities()})
	})
	adm.Get("/roles/:key", manage, func(c fiber.Ctx) error {
		key, err := keyParam(c)
		if err != nil {
			return err
		}
		role, err := d.Auth.GetRole(c.Context(), key)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, role)
	})
	adm.Post("/roles", manage, requireSecondStep(d), idempotentCreate(d), func(c fiber.Ctx) error {
		type newRole struct {
			auth.RoleInput
			CopyOf auth.Role `json:"copy_of"`
		}
		in, err := bindBody[newRole](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		role, err := d.Auth.CreateRole(c.Context(), u, in.RoleInput, in.CopyOf)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: string(role.Key), ObjectName: role.Label})
		return sendData(c, fiber.StatusCreated, role)
	})
	adm.Put("/roles/:key", manage, requireSecondStep(d), func(c fiber.Ctx) error {
		key, err := keyParam(c)
		if err != nil {
			return err
		}
		in, err := bindBody[auth.RoleInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		role, err := d.Auth.UpdateRole(c.Context(), u, key, in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: string(role.Key), ObjectName: role.Label})
		return sendData(c, fiber.StatusOK, role)
	})
	adm.Delete("/roles/:key", manage, func(c fiber.Ctx) error {
		key, err := keyParam(c)
		if err != nil {
			return err
		}
		var updatedAt *time.Time
		if raw, sent := c.Queries()["updated_at"]; sent {
			t, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "updated_at must be an RFC 3339 time")
			}
			updatedAt = &t
		}
		role, err := d.Auth.DeleteRole(c.Context(), key, updatedAt)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: string(role.Key), ObjectName: role.Label})
		return c.SendStatus(fiber.StatusNoContent)
	})
}
