package httpapi

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

type translationProgressResponse struct {
	Lang        string `json:"lang"`
	Name        string `json:"name"`
	EntryExists bool   `json:"entry_exists"`
	// Type is there for an entry the caller may not open too: the shared
	// fields of a translation follow an entry of the same type.
	Type              string          `json:"type,omitempty"`
	EntryID           *uuid.UUID      `json:"entry_id,omitempty"`
	Title             string          `json:"title,omitempty"`
	Status            string          `json:"status,omitempty"`
	TranslationStatus string          `json:"translation_status,omitempty"`
	SourceChanged     *bool           `json:"source_changed,omitempty"`
	UpdatedAt         *time.Time      `json:"updated_at,omitempty"`
	Translator        *content.Author `json:"translator,omitempty"`
	SourceChangedAt   *time.Time      `json:"source_changed_at,omitempty"`
	SourceChangedBy   *content.Author `json:"source_changed_by,omitempty"`
	// UntranslatedFields is content.TranslationProgress's.
	UntranslatedFields []string `json:"untranslated_fields,omitempty"`
}

func redactTranslationProgress(u *auth.User, list []content.TranslationProgress) []translationProgressResponse {
	out := make([]translationProgressResponse, 0, len(list))
	for _, item := range list {
		progress := translationProgressResponse{Lang: item.Lang, Name: item.Name, EntryExists: item.EntryID != nil, Type: item.Type}
		if item.EntryID == nil || auth.CanAccessEntry(u, item.AuthorID) {
			sourceChanged := item.SourceChanged
			progress.EntryID = item.EntryID
			progress.Title = item.Title
			progress.Status = item.Status
			progress.TranslationStatus = item.TranslationStatus
			progress.SourceChanged = &sourceChanged
			progress.UpdatedAt = item.UpdatedAt
			progress.Translator = item.Translator
			progress.SourceChangedAt = item.SourceChangedAt
			progress.SourceChangedBy = item.SourceChangedBy
			progress.UntranslatedFields = item.UntranslatedFields
		}
		out = append(out, progress)
	}
	return out
}

// bindEntryInput refuses a body that is not valid UTF-8, which encoding/json
// would otherwise store with each bad byte silently replaced by U+FFFD.
func bindEntryInput(c fiber.Ctx) (content.Input, error) {
	if !utf8.Valid(c.Body()) {
		return content.Input{}, fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
	}
	return bindBody[content.Input](c)
}

// assignableEntry reads the entry of an assignment route and checks that the
// caller may edit it.
func assignableEntry(c fiber.Ctx, d Deps) (content.Entry, error) {
	var zero content.Entry
	id, err := uuidParam(c, "id")
	if err != nil {
		return zero, err
	}
	e, err := d.Store.Get(c.Context(), id)
	if err != nil {
		return zero, err
	}
	u, _ := auth.UserFromContext(c)
	if !auth.CanEditEntry(u, e.AuthorID, e.Status) {
		return zero, fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	return e, nil
}

// maxLinkIDs keeps the address of GET /entries/links well under Fiber's 4096
// bytes for a request line and headers.
const maxLinkIDs = 50

// maxLinkAddress bounds the address GET /entries/link-target looks up, in bytes.
const maxLinkAddress = 2048

func linkReader(u *auth.User, d Deps) content.LinkReader {
	return content.LinkReader{AuthorID: auth.OwnEntriesOnly(u), Menus: u.Has(auth.CapMenusManage), SiteURL: d.SiteURL}
}

func registerEntryRoutes(adm fiber.Router, d Deps) {
	adm.Get("/entries", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		after, err := listCursor(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		f := content.ListFilter{Type: c.Query("type"), Lang: c.Query("lang"), Status: c.Query("status"), Q: c.Query("q"),
			Sort: c.Query("sort"), Limit: limit, Offset: offset, After: after}
		if raw := c.Query("translation_group"); raw != "" {
			group, err := uuid.Parse(raw)
			if err != nil {
				return content.ValidationError{Msg: "translation_group must be a UUID", Field: "translation_group"}
			}
			f.TranslationGroup = &group
		}
		if raw := c.Query("scheduled_change"); raw != "" {
			scheduled, err := strconv.ParseBool(raw)
			if err != nil {
				return content.ValidationError{Msg: "scheduled_change must be true or false", Field: "scheduled_change"}
			}
			f.ScheduledChange = &scheduled
		}
		if raw := c.Query("imported_html"); raw != "" {
			imported, err := strconv.ParseBool(raw)
			if err != nil {
				return content.ValidationError{Msg: "imported_html must be true or false", Field: "imported_html"}
			}
			f.ImportedHTML = &imported
		}
		if raw := c.Query("in_trash"); raw != "" {
			inTrash, err := strconv.ParseBool(raw)
			if err != nil {
				return content.ValidationError{Msg: "in_trash must be true or false", Field: "in_trash"}
			}
			f.InTrash = &inTrash
		}
		f.ReviewState = c.Query("review_state")
		if raw := c.Query("assignee"); raw != "" {
			assignee, err := uuid.Parse(raw)
			if err != nil {
				return content.ValidationError{Msg: "assignee must be a UUID", Field: "assignee"}
			}
			f.Assignee = &assignee
		}
		for _, id := range []struct {
			name string
			dst  **uuid.UUID
		}{{"author", &f.Author}, {"tag", &f.Tag}, {"category", &f.Category}} {
			if raw := c.Query(id.name); raw != "" {
				v, err := uuid.Parse(raw)
				if err != nil {
					return content.ValidationError{Msg: id.name + " must be a UUID", Field: id.name}
				}
				*id.dst = &v
			}
		}
		for _, date := range []struct {
			name string
			dst  **time.Time
			add  time.Duration
		}{{"updated_from", &f.UpdatedFrom, 0}, {"updated_to", &f.UpdatedTo, 24 * time.Hour}} {
			if raw := c.Query(date.name); raw != "" {
				day, err := time.Parse(time.DateOnly, raw)
				if err != nil {
					return content.ValidationError{Msg: date.name + " must be a date (YYYY-MM-DD)", Field: date.name}
				}
				day = day.Add(date.add)
				*date.dst = &day
			}
		}
		if raw := c.Query("publish_month"); raw != "" {
			month, err := time.Parse("2006-01", raw)
			if err != nil {
				return content.ValidationError{Msg: "publish_month must be a month (YYYY-MM)", Field: "publish_month"}
			}
			f.PublishMonth = &month
		}
		for _, at := range []struct {
			name string
			dst  **time.Time
		}{{"publish_from", &f.PublishFrom}, {"publish_to", &f.PublishTo}} {
			if raw := c.Query(at.name); raw != "" {
				t, err := time.Parse(time.RFC3339, raw)
				if err != nil {
					return content.ValidationError{Msg: at.name + " must be an RFC 3339 time", Field: at.name}
				}
				*at.dst = &t
			}
		}
		f.AuthorID = auth.OwnEntriesOnly(u)
		f.FileNames = u.Has(auth.CapMediaUpload)
		page, err := d.Store.ListPage(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(page)
	})
	adm.Get("/entries/links", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		raw := strings.Split(c.Query("ids"), ",")
		if len(raw) > maxLinkIDs {
			return content.ValidationError{Msg: fmt.Sprintf("ids takes at most %d entry ids", maxLinkIDs), Field: "ids"}
		}
		ids := make([]uuid.UUID, len(raw))
		for i, one := range raw {
			var err error
			if ids[i], err = uuid.Parse(one); err != nil {
				return content.ValidationError{Msg: "ids must be entry ids separated by commas", Field: "ids"}
			}
		}
		u, _ := auth.UserFromContext(c)
		links, err := d.Store.LinkedEntries(c.Context(), ids, auth.OwnEntriesOnly(u))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, links)
	})
	adm.Get("/entries/link-target", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		href := c.Query("href")
		if href == "" || len(href) > maxLinkAddress {
			return content.ValidationError{Msg: fmt.Sprintf("href must be an address of at most %d bytes", maxLinkAddress), Field: "href"}
		}
		if !utf8.ValidString(href) || strings.ContainsRune(href, 0) {
			return content.ValidationError{Msg: "href must be UTF-8 text without NUL characters", Field: "href"}
		}
		u, _ := auth.UserFromContext(c)
		link, err := d.Store.LinkTo(c.Context(), href, linkReader(u, d))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, link)
	})
	adm.Get("/entries/:id", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Store.GetForEdit(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		e, err = d.Store.WithDetails(c.Context(), e)
		if err != nil {
			return err
		}
		e, err = d.Store.WithAudit(c.Context(), e)
		if err != nil {
			return err
		}
		_, noSession := sessionCookieUser(c)
		e, err = d.Store.WithReview(c.Context(), e, u, noSession == nil)
		if err != nil {
			return err
		}
		return entryWithETag(c, e)
	})
	adm.Get("/entries/:id/translations", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		list, err := d.Store.TranslationStatuses(c.Context(), e.TranslationGroup)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, redactTranslationProgress(u, list))
	})
	adm.Get("/entries/:id/releases", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		list, err := d.Releases.ForEntry(c.Context(), id, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/entries/:id/links", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		e, err := d.Store.GetForEdit(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		page, err := d.Store.EntryLinks(c.Context(), e, linkReader(u, d), limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(page)
	})
	adm.Get("/entries/:id/references", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		e, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		page, err := d.Store.EntryReferences(c.Context(), e, linkReader(u, d), limit, offset)
		if errors.Is(err, db.ErrTimeout) {
			c.Set(fiber.HeaderRetryAfter, publicRetryAfter)
			return fiber.NewError(fiber.StatusServiceUnavailable, listTooSlow)
		}
		if err != nil {
			return err
		}
		return c.JSON(page)
	})
	// Creates, copies, imports, saves and autosaves share one count per user,
	// with the MCP tools that write.
	saveLimit := limitBy(d.entrySaves, byUser, "too many saves, try again in a minute")
	adm.Post("/entries", auth.Require(auth.CapEntriesCreate), saveLimit, idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindEntryInput(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.Create(c.Context(), in, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return sendEntry(c, fiber.StatusCreated, e)
	})
	adm.Post("/entries/bulk", auth.RequireAny(auth.CapEntriesPublishOwn, auth.CapEntriesPublishAny,
		auth.CapEntriesEditOwn, auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		in, err := bindBody[content.BulkInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		results, err := d.Store.Bulk(c.Context(), in, u)
		if err != nil {
			return err
		}
		changed := 0
		for _, result := range results {
			if result.OK {
				changed++
			}
		}
		action := in.Action
		if action == content.BulkStatus {
			action = statusChange(in.Status)
		}
		noteAudit(c, auditNote{Action: "entries.bulk_" + action, Changes: changed, Skip: changed == 0})
		return c.JSON(fiber.Map{"results": results})
	})
	registerEntryMarkdownRoutes(adm, d, saveLimit)
	adm.Post("/entries/:id/duplicate", auth.Require(auth.CapEntriesCreate), saveLimit, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.Duplicate(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return sendEntry(c, fiber.StatusCreated, e)
	})
	adm.Put("/entries/:id", auth.RequireAny(auth.CapEntriesEditOwn, auth.CapEntriesEditAny), saveLimit, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		version, err := ifMatchVersion(c)
		if err != nil {
			return err
		}
		in, err := bindEntryInput(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		opts := content.SaveOptions{IfVersion: version, Autosave: c.Query("autosave") == "1"}
		e, err := d.Store.Save(c.Context(), id, in, u, opts)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title, DraftStartedAt: e.DraftStartedAt})
		return entryWithETag(c, e)
	})
	adm.Post("/entries/:id/status", auth.RequireAny(auth.CapEntriesPublishOwn, auth.CapEntriesPublishAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type statusInput struct {
			Status           string     `json:"status"`
			PublishAt        *time.Time `json:"publish_at"`
			OverrideApproval bool       `json:"override_approval"`
		}
		body, err := bindBody[statusInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		var e content.Entry
		switch {
		case !body.OverrideApproval:
			e, err = d.Store.SetStatusAs(c.Context(), id, body.Status, body.PublishAt, u)
		case body.Status != "published":
			// The scheduler checks the approval again, so a scheduled override would not hold.
			return content.ValidationError{Msg: "override_approval applies only to status published", Field: "override_approval"}
		default:
			// The override is a person's way out at the admin, never a token's:
			// an agent must not skip review (https://github.com/sillcms/sill/issues/364).
			if _, err := sessionCookieUser(c); err != nil {
				return err
			}
			e, err = d.Store.PublishOverridingApproval(c.Context(), id, u)
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{Action: "entries." + statusChange(e.Status), ObjectID: e.ID.String(), ObjectName: e.Title})
		return sendEntry(c, fiber.StatusOK, e)
	})
	adm.Put("/entries/:id/assignees", auth.RequireAny(auth.CapEntriesEditOwn, auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		entry, err := assignableEntry(c, d)
		if err != nil {
			return err
		}
		in, err := bindBody[content.AssignmentInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		a, err := d.Store.Assign(c.Context(), entry.ID, in, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: entry.ID.String(), ObjectName: entry.Title})
		return sendData(c, fiber.StatusOK, a)
	})
	adm.Delete("/entries/:id/assignees/:userId", auth.RequireAny(auth.CapEntriesEditOwn, auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		entry, err := assignableEntry(c, d)
		if err != nil {
			return err
		}
		userID, err := uuidParam(c, "userId")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		a, err := d.Store.Unassign(c.Context(), entry.ID, userID, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: entry.ID.String(), ObjectName: entry.Title})
		return sendData(c, fiber.StatusOK, a)
	})
	adm.Delete("/entries/:id", auth.RequireAny(auth.CapEntriesDeleteOwn, auth.CapEntriesDeleteAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanDeleteEntry(u, current.AuthorID, current.Status) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		deleted, err := d.Store.Delete(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: id.String(), ObjectName: deleted.Title})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// statusChange is the audit log's word for giving an entry a status.
func statusChange(status string) string {
	switch status {
	case "published":
		return "publish"
	case "draft":
		return "unpublish"
	case "scheduled":
		return "schedule"
	default:
		return status
	}
}
