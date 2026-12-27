package httpapi

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/comments"
)

func registerCommentRoutes(adm fiber.Router, d Deps) {
	moderate := auth.Require(auth.CapCommentsModerate)
	adm.Get("/comments", moderate, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		filter := comments.ListFilter{State: c.Query("state"), Lang: strings.TrimSpace(c.Query("lang")), Email: c.Query("email"), Limit: limit, Offset: offset}
		if raw := c.Query("entry_id"); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "entry_id must be a UUID")
			}
			filter.EntryID = &id
		}
		list, total, err := d.Comments.List(c.Context(), filter)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		for i := range list {
			list[i].Entry = list[i].Entry.For(u)
		}
		return c.JSON(fiber.Map{"data": list, "total": total})
	})
	adm.Get("/comments/:id", moderate, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		comment, err := d.Comments.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendComment(c, comment)
	})
	adm.Patch("/comments/:id", moderate, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[struct {
			State   string `json:"state"`
			Version *int   `json:"version"`
		}](c)
		if err != nil {
			return err
		}
		if in.Version == nil {
			return comments.ValidationError{Msg: "version is required", Field: "version"}
		}
		comment, err := d.Comments.Moderate(c.Context(), id, in.State, *in.Version)
		if err != nil {
			return err
		}
		return sendComment(c, comment)
	})
	adm.Post("/comments/bulk", moderate, func(c fiber.Ctx) error {
		in, err := bindBody[struct {
			Items []comments.VersionedItem `json:"items"`
			State string                   `json:"state"`
		}](c)
		if err != nil {
			return err
		}
		changed, err := d.Comments.BulkModerate(c.Context(), in.Items, in.State)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: len(changed)})
		return c.JSON(fiber.Map{"data": fiber.Map{"changed": len(changed)}})
	})
	adm.Post("/comments/delete-by-email", moderate, func(c fiber.Ctx) error {
		in, err := bindBody[struct {
			Email string `json:"email"`
		}](c)
		if err != nil {
			return err
		}
		deleted, err := d.Comments.DeleteByEmail(c.Context(), in.Email)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: int(deleted)})
		return c.JSON(fiber.Map{"data": fiber.Map{"deleted": deleted}})
	})
}

func sendComment(c fiber.Ctx, comment comments.Comment) error {
	u, _ := auth.UserFromContext(c)
	comment.Entry = comment.Entry.For(u)
	return sendData(c, fiber.StatusOK, comment)
}
