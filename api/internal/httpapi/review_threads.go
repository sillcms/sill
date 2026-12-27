package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// registerReviewThreadRoutes adds the review comment thread routes. The store
// checks the entry itself: reading needs access to it, writing needs
// permission to edit it.
func registerReviewThreadRoutes(adm fiber.Router, d Deps) {
	adm.Get("/entries/:id/review/threads", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		list, err := d.Store.ReviewThreads(c.Context(), id, u, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/entries/:id/review/threads", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[content.ReviewThreadInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		t, err := d.Store.CreateReviewThread(c.Context(), id, in, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: t.ID.String()})
		return sendData(c, fiber.StatusCreated, t)
	})
	adm.Post("/entries/:id/review/threads/:threadId/comments", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, threadID, err := threadParams(c)
		if err != nil {
			return err
		}
		type replyInput struct {
			Body string `json:"body"`
		}
		in, err := bindBody[replyInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		t, err := d.Store.ReplyToReviewThread(c.Context(), id, threadID, in.Body, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, t)
	})
	adm.Post("/entries/:id/review/threads/:threadId/resolve", auth.Require(auth.CapEntriesEditOwn), setThreadResolved(d, true))
	adm.Post("/entries/:id/review/threads/:threadId/reopen", auth.Require(auth.CapEntriesEditOwn), setThreadResolved(d, false))
}

func setThreadResolved(d Deps, resolved bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, threadID, err := threadParams(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		t, err := d.Store.SetReviewThreadResolved(c.Context(), id, threadID, resolved, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, t)
	}
}

func threadParams(c fiber.Ctx) (entryID, threadID uuid.UUID, err error) {
	if entryID, err = uuidParam(c, "id"); err != nil {
		return entryID, threadID, err
	}
	threadID, err = uuidParam(c, "threadId")
	return entryID, threadID, err
}
