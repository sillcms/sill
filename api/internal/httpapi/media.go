package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/media"
)

func registerMediaRoutes(_, adm fiber.Router, d Deps) {
	adm.Post("/media", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		file, err := c.FormFile("file")
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "file is required")
		}
		if file.Size > d.MediaMaxBytes {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.Create(c.Context(), file.Filename, c.FormValue("alt"), in, d.MediaMaxBytes, u)
		var validation media.ValidationError
		if errors.As(err, &validation) && validation.Msg == "file is too large" {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, validation.Msg)
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, item)
	})
	adm.Post("/media/uploads", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		type uploadInput struct {
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			Size        int64  `json:"size"`
		}
		body, err := bindBody[uploadInput](c)
		if err != nil {
			return err
		}
		if body.Filename == "" {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "filename is required")
		}
		if body.Size > d.MediaMaxBytes {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
		}
		u, _ := auth.UserFromContext(c)
		grant, err := d.Media.CreateSignedUpload(c.Context(), body.Filename, body.ContentType, body.Size, d.MediaMaxBytes, u)
		if errors.Is(err, media.ErrSignedUploadsUnsupported) {
			return fiber.NewError(fiber.StatusNotImplemented, "signed uploads require MEDIA_DRIVER=s3")
		}
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(grant)
	})
	adm.Post("/media/uploads/:id/complete", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.CompleteSignedUpload(c.Context(), id, d.MediaMaxBytes, u)
		if errors.Is(err, media.ErrSignedUploadsUnsupported) {
			return fiber.NewError(fiber.StatusNotImplemented, "signed uploads require MEDIA_DRIVER=s3")
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Get("/media", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		items, err := d.Media.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, items)
	})
	adm.Patch("/media/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type altInput struct {
			Alt string `json:"alt"`
		}
		body, err := bindBody[altInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.UpdateAlt(c.Context(), id, body.Alt, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Delete("/media/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Media.Delete(c.Context(), id, u); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
