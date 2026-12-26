package httpapi

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// folderQuery reads an optional folder id from the query string. An absent
// value reports set false; "root" names the library root.
func folderQuery(c fiber.Ctx, name string) (set bool, id *uuid.UUID, err error) {
	raw := c.Query(name)
	switch raw {
	case "":
		return false, nil, nil
	case "root":
		return true, nil, nil
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return false, nil, media.ValidationError{Msg: name + " must be a folder id or root", Field: name}
	}
	return true, &parsed, nil
}

func registerMediaRoutes(adm fiber.Router, d Deps) {
	adm.Post("/media", auth.Require(auth.CapMediaUpload), receiveUpload(d), idempotentCreate(d), func(c fiber.Ctx) error {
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
		var folderID *uuid.UUID
		if raw := c.FormValue("folder_id"); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil {
				return media.ValidationError{Msg: "folder_id is not a valid id", Field: "folder_id"}
			}
			folderID = &id
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.Create(c.Context(), file.Filename, c.FormValue("alt"), c.FormValue("caption"), folderID, in, d.MediaMaxBytes, u)
		var validation media.ValidationError
		if errors.As(err, &validation) && validation.Msg == "file is too large" {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, validation.Msg)
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return sendData(c, fiber.StatusCreated, item)
	})
	adm.Post("/media/uploads", auth.Require(auth.CapMediaUpload), idempotentCreate(d), func(c fiber.Ctx) error {
		type uploadInput struct {
			Filename    string     `json:"filename"`
			ContentType string     `json:"content_type"`
			Size        int64      `json:"size"`
			FolderID    *uuid.UUID `json:"folder_id"`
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
		grant, err := d.Media.CreateSignedUpload(c.Context(), body.Filename, body.ContentType, body.FolderID, body.Size, d.MediaMaxBytes, u)
		if errors.Is(err, media.ErrSignedUploadsUnsupported) {
			return fiber.NewError(fiber.StatusNotImplemented, "signed uploads require MEDIA_DRIVER=s3")
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: grant.ID.String(), ObjectName: grant.Filename})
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
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Get("/media", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		after, err := listCursor(c)
		if err != nil {
			return err
		}
		inFolder, folderID, err := folderQuery(c, "folder_id")
		if err != nil {
			return err
		}
		var missingAlt bool
		if raw := c.Query("missing_alt"); raw != "" {
			if missingAlt, err = strconv.ParseBool(raw); err != nil {
				return media.ValidationError{Msg: "missing_alt must be true or false", Field: "missing_alt"}
			}
		}
		var unused bool
		if raw := c.Query("unused"); raw != "" {
			if unused, err = strconv.ParseBool(raw); err != nil {
				return media.ValidationError{Msg: "unused must be true or false", Field: "unused"}
			}
		}
		var mimes []string
		if raw := c.Query("mime"); raw != "" {
			mimes = strings.Split(raw, ",")
		}
		page, err := d.Media.ListPage(c.Context(), media.ListFilter{InFolder: inFolder, FolderID: folderID, Lang: c.Query("lang"), Q: strings.TrimSpace(c.Query("q")), Kind: c.Query("type"), MIME: mimes, MissingAlt: missingAlt, Unused: unused, Sort: c.Query("sort"), Limit: limit, Offset: offset, After: after})
		if err != nil {
			return err
		}
		return c.JSON(page)
	})
	adm.Get("/media/folders", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		_, parentID, err := folderQuery(c, "parent_id")
		if err != nil {
			return err
		}
		list, total, err := d.Media.ListFolders(c.Context(), parentID, limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "total": total})
	})
	adm.Post("/media/folders", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		in, err := bindBody[media.FolderInput](c)
		if err != nil {
			return err
		}
		f, err := d.Media.CreateFolder(c.Context(), in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: f.ID.String(), ObjectName: f.Name})
		return sendData(c, fiber.StatusCreated, f)
	})
	adm.Get("/media/folders/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		f, err := d.Media.GetFolder(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, f)
	})
	adm.Patch("/media/folders/:id", auth.Require(auth.CapMediaManageAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type folderPatch struct {
			Name     *string            `json:"name"`
			ParentID content.OptionalID `json:"parent_id"`
		}
		body, err := bindBody[folderPatch](c)
		if err != nil {
			return err
		}
		f, err := d.Media.UpdateFolder(c.Context(), id, media.FolderPatch{Name: body.Name, SetParent: body.ParentID.Set, ParentID: body.ParentID.ID})
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: f.ID.String(), ObjectName: f.Name})
		return sendData(c, fiber.StatusOK, f)
	})
	adm.Delete("/media/folders/:id", auth.Require(auth.CapMediaManageAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		f, err := d.Media.DeleteFolder(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: f.ID.String(), ObjectName: f.Name})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/media/move", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		type moveInput struct {
			IDs      []uuid.UUID        `json:"ids"`
			FolderID content.OptionalID `json:"folder_id"`
		}
		body, err := bindBody[moveInput](c)
		if err != nil {
			return err
		}
		if !body.FolderID.Set {
			return media.ValidationError{Msg: "folder_id is required; use null for the library root", Field: "folder_id"}
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Media.Move(c.Context(), body.IDs, body.FolderID.ID, u); err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: len(body.IDs)})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/media/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		item, err := d.Media.GetDetail(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Patch("/media/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type mediaPatch struct {
			Alt        *string             `json:"alt"`
			Caption    *string             `json:"caption"`
			FolderID   content.OptionalID  `json:"folder_id"`
			FocalPoint media.OptionalFocal `json:"focal_point"`
		}
		body, err := bindBody[mediaPatch](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.Update(c.Context(), id, media.Patch{Alt: body.Alt, Caption: body.Caption, SetFolder: body.FolderID.Set, FolderID: body.FolderID.ID, Focal: body.FocalPoint}, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Put("/media/:id/file", auth.Require(auth.CapMediaUpload), fileToReplace(d), receiveUpload(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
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
		defer func() { _ = in.Close() }()
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.Replace(c.Context(), id, fiber.Locals[media.StoredFile](c, replacedFileKey{}), in, d.MediaMaxBytes, u)
		var validation media.ValidationError
		if errors.As(err, &validation) && validation.Msg == "file is too large" {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, validation.Msg)
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return sendData(c, fiber.StatusOK, item)
	})
	adm.Get("/media/:id/usage", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		usage, err := d.Media.Usage(c.Context(), id, u)
		if err != nil {
			return err
		}
		return c.JSON(usage)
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
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return sendData(c, fiber.StatusOK, media.Text{Lang: c.Params("lang"), Alt: item.Alt, Caption: item.Caption})
	})
	adm.Delete("/media/:id", auth.Require(auth.CapMediaUpload), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		item, err := d.Media.Delete(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: item.ID.String(), ObjectName: item.Filename})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// replacedFileKey holds the media.StoredFile that fileToReplace read.
type replacedFileKey struct{}

// fileToReplace reads which file an upload replaces. It goes before
// receiveUpload: a slow upload can take minutes, and another replace can finish
// meanwhile. One that finished before this request reached the handlers is
// overwritten, as the later of two replaces.
func fileToReplace(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		file, err := d.Media.StoredFile(c.Context(), id)
		if err != nil {
			return err
		}
		fiber.Locals(c, replacedFileKey{}, file)
		return c.Next()
	}
}
