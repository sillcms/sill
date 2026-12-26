package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/importer"
)

func importMaxBytes(d Deps) int64 {
	if d.ImportMaxBytes > 0 {
		return d.ImportMaxBytes
	}
	return importer.MaxWXRBytes
}

func registerImportRoutes(adm fiber.Router, d Deps) {
	adm.Post("/imports/wordpress/wxr", auth.Require(auth.CapImportsManage), receiveUpload(d), idempotentCreate(d), func(c fiber.Ctx) error {
		file, err := c.FormFile("file")
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "file is required")
		}
		maxBytes := importMaxBytes(d)
		if file.Size > maxBytes {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		var userID uuid.UUID
		if u, ok := auth.UserFromContext(c); ok {
			userID = u.ID
		}
		run, err := d.Imports.CreateWXRScan(c.Context(), userID, file.Filename, in, maxBytes)
		if errors.Is(err, importer.ErrTooLarge) {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, run)
	})
	adm.Get("/imports/wordpress/runs/:id", auth.Require(auth.CapImportsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		run, err := d.Imports.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, run)
	})
	adm.Post("/imports/wordpress/runs/:id/import", auth.Require(auth.CapImportsManage), requireSecondStep(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		var userID uuid.UUID
		createAccounts := true
		if u, ok := auth.UserFromContext(c); ok {
			userID = u.ID
			createAccounts = u.Scopes == nil
		}
		run, err := d.Imports.StartImport(c.Context(), userID, id, createAccounts)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, run)
	})
	adm.Post("/imports/wordpress/runs/:id/retry", auth.Require(auth.CapImportsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		run, err := d.Imports.Retry(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, run)
	})
}
