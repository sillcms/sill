package httpapi

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/comments"
	"gocms/api/internal/sitecache"
)

// registerCommentFormRoutes serves only the site's own renderer and front
// door. These routes are deliberately outside the public API: no CORS, no
// OpenAPI entry and no access without the process's site key.
func registerCommentFormRoutes(app *fiber.App, d Deps) {
	form := func(c fiber.Ctx) error {
		if d.CommentTokens == nil || !sitecache.FromSite(c, d.SiteKey) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		entryID, err := exactUUID(c.Params("entry"))
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		var parentID *uuid.UUID
		if raw := strings.TrimSpace(c.Query("reply_to")); raw != "" {
			parent, err := exactUUID(raw)
			if err != nil {
				return fiber.NewError(fiber.StatusNotFound, "not found")
			}
			parentID = &parent
		}
		target, err := d.Comments.FormTarget(c.Context(), entryID, parentID)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(fiber.Map{"data": fiber.Map{
			"entry_id": target.EntryID,
			"lang":     target.Lang,
			"title":    target.Title,
			"path":     target.Path,
			"parent":   target.Parent,
			"token":    d.CommentTokens.Sign(entryID, parentID),
		}})
	}
	submit := func(c fiber.Ctx) error {
		if d.CommentTokens == nil || !sitecache.FromSite(c, d.SiteKey) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		entryID, err := exactUUID(c.Params("entry"))
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		token, err := d.CommentTokens.Parse(c.FormValue("token"))
		if err != nil || token.EntryID != entryID {
			problem := fiber.Map{
				"type":   "about:blank",
				"title":  "Conflict",
				"status": fiber.StatusConflict,
				"detail": "the comment form token is old or changed",
				"error":  "the comment form token is old or changed",
				"code":   "comment_form_token",
			}
			if errors.Is(err, comments.ErrOldToken) && token.EntryID == entryID {
				problem["token"] = d.CommentTokens.Renew(token)
			}
			return c.Status(fiber.StatusConflict).JSON(problem)
		}
		result, err := d.Comments.Submit(c.Context(), comments.SubmissionInput{
			Token:   token,
			Name:    c.FormValue("name"),
			Email:   c.FormValue("email"),
			Body:    c.FormValue("body"),
			Website: c.FormValue("website"),
		})
		if err != nil {
			return err
		}
		// Pending, spam and a duplicate all answer alike. The state stays inside
		// this trusted response and is not part of what the renderer shows.
		_ = result
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(fiber.Map{"data": fiber.Map{"sent": true}})
	}
	app.Get("/api/internal/comments/form/:entry", form)
	app.Head("/api/internal/comments/form/:entry", form)
	app.Post("/api/internal/comments/submit/:entry", submit)
}

func exactUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id.String() != raw {
		return uuid.Nil, errors.New("not a canonical UUID")
	}
	return id, nil
}
