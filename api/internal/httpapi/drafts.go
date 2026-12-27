package httpapi

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// ifMatchVersion reads the entry version a write was made against.
func ifMatchVersion(c fiber.Ctx) (int, error) {
	ifMatch := c.Get(fiber.HeaderIfMatch)
	if ifMatch == "" {
		return 0, fiber.NewError(fiber.StatusPreconditionRequired, `If-Match header with the entry version is required, e.g. If-Match: "3"`)
	}
	version, ok := parseIfMatch(ifMatch)
	if !ok {
		return 0, fiber.NewError(fiber.StatusBadRequest, `If-Match must be one quoted entry version, e.g. If-Match: "3"`)
	}
	return version, nil
}

// parseIfMatch accepts exactly one strong entity tag holding a positive
// integer. Weak tags are refused: If-Match uses strong comparison, and the
// ETags sent are strong.
func parseIfMatch(s string) (int, bool) {
	if len(s) < 3 || s[0] != '"' || s[len(s)-1] != '"' || s[1] == '0' {
		return 0, false
	}
	digits := s[1 : len(s)-1]
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	version, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	return version, true
}

func entryWithETag(c fiber.Ctx, e content.Entry) error {
	c.Set(fiber.HeaderETag, strconv.Quote(strconv.Itoa(e.Version)))
	return sendEntry(c, fiber.StatusOK, e)
}

// sendEntry answers with the entry as the caller may see it.
func sendEntry(c fiber.Ctx, status int, e content.Entry) error {
	u, _ := auth.UserFromContext(c)
	return sendData(c, status, e.ForReader(u))
}

func registerDraftRoutes(adm fiber.Router, d Deps) {
	adm.Post("/entries/:id/draft/publish", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		version, err := ifMatchVersion(c)
		if err != nil {
			return err
		}
		type publishInput struct {
			OverrideApproval bool `json:"override_approval"`
		}
		var body publishInput
		if len(c.Body()) > 0 {
			if body, err = bindBody[publishInput](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		var e content.Entry
		if body.OverrideApproval {
			// As on the status route, only a person at the admin may override.
			if _, err := sessionCookieUser(c); err != nil {
				return err
			}
			e, err = d.Store.PublishDraftOverridingApproval(c.Context(), id, version, u)
		} else {
			e, err = d.Store.PublishDraft(c.Context(), id, version, u)
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return entryWithETag(c, e)
	})
	adm.Post("/entries/:id/draft/schedule", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type scheduleInput struct {
			PublishAt *time.Time `json:"publish_at"`
		}
		body, err := bindBody[scheduleInput](c)
		if err != nil {
			return err
		}
		if body.PublishAt == nil {
			return content.ValidationError{Msg: "publish_at is required", Field: "publish_at"}
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.ScheduleDraft(c.Context(), id, *body.PublishAt, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return entryWithETag(c, e)
	})
	adm.Delete("/entries/:id/draft/schedule", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.CancelScheduledDraft(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return entryWithETag(c, e)
	})
	adm.Delete("/entries/:id/draft", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		version, err := ifMatchVersion(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.DiscardDraft(c.Context(), id, version, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return entryWithETag(c, e)
	})
}
