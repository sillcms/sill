package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/exports"
)

func registerExportRoutes(adm fiber.Router, d Deps) {
	adm.Get("/exports", auth.Require(auth.CapExportsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Exports.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/exports", auth.Require(auth.CapExportsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[exports.Input](c)
		if err != nil {
			return err
		}
		userID := uuid.Nil
		if u, ok := auth.UserFromContext(c); ok {
			userID = u.ID
		}
		r, err := d.Exports.Create(c.Context(), userID, in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: r.ID.String()})
		return sendData(c, fiber.StatusAccepted, r)
	})
	adm.Get("/exports/:id", auth.Require(auth.CapExportsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		r, err := d.Exports.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Get("/exports/:id/download", auth.Require(auth.CapExportsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		r, file, err := d.Exports.Open(c.Context(), id)
		if errors.Is(err, exports.ErrExpired) {
			return fiber.NewError(fiber.StatusGone, "export has expired")
		}
		if err != nil {
			return err
		}
		name, contentType := r.File()
		c.Set(fiber.HeaderContentType, contentType)
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set("X-Content-Type-Options", "nosniff")
		return c.SendStream(file, int(r.SizeBytes))
	})
}
