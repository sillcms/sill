package httpapi

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/media"
)

func registerMediaRoutes(adm fiber.Router, d Deps) {
	adm.Post("/media", auth.Require(auth.CapMediaUpload), idempotentCreate(d), func(c fiber.Ctx) error {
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
		item, err := d.Media.Create(c.Context(), file.Filename, c.FormValue("alt"), c.FormValue("caption"), in, d.MediaMaxBytes, u)
		var validation media.ValidationError
		if errors.As(err, &validation) && validation.Msg == "file is too large" {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, validation.Msg)
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, item)
	})
	adm.Post("/media/uploads", auth.Require(auth.CapMediaUpload), idempotentCreate(d), func(c fiber.Ctx) error {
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
		var items []media.Item
		lang := c.Query("lang")
		if q := strings.TrimSpace(c.Query("q")); q != "" {
			items, err = d.Media.Search(c.Context(), q, lang, limit, offset)
		} else if lang == "" {
			items, err = d.Media.List(c.Context(), limit, offset)
		} else {
			items, err = d.Media.ListLocalized(c.Context(), limit, offset, lang)
		}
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
		type textPatch struct {
			Alt     *string `json:"alt"`
			Caption *string `json:"caption"`
		}
		body, err := bindBody[textPatch](c)
		if err != nil {
			return err
		}
		if body.Alt == nil && body.Caption == nil {
			return media.ValidationError{Msg: "alt or caption is required"}
		}
		current, err := d.Media.Get(c.Context(), id)
		if err != nil {
			return err
		}
		text := media.Text{Alt: current.Alt, Caption: current.Caption}
		if body.Alt != nil {
			text.Alt = *body.Alt
		}
		if body.Caption != nil {
			text.Caption = *body.Caption
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.UpdateText(c.Context(), id, "", text, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Get("/media/:id/translations/:lang", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		text, err := d.Media.GetText(c.Context(), id, c.Params("lang"))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, text)
	})
	adm.Put("/media/:id/translations/:lang", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type textInput struct {
			Alt     *string `json:"alt"`
			Caption *string `json:"caption"`
		}
		body, err := bindBody[textInput](c)
		if err != nil {
			return err
		}
		if body.Alt == nil || body.Caption == nil {
			return media.ValidationError{Msg: "alt and caption are required"}
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.UpdateText(c.Context(), id, c.Params("lang"), media.Text{Alt: *body.Alt, Caption: *body.Caption}, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, media.Text{Lang: c.Params("lang"), Alt: item.Alt, Caption: item.Caption})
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
