package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/livepreview"
)

// LivePreviewRevisionHeader carries the pane's send counter.
const LivePreviewRevisionHeader = "X-Live-Preview-Revision"

type livePreview struct {
	Token     string    `json:"token"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// canLivePreview mirrors the admin's Preview toggle: the caller reads entries
// and may change this one's fields, since the draft they send is unsaved text.
func canLivePreview(u *auth.User, e content.Entry) bool {
	return u != nil && u.Has(auth.CapEntriesRead) && auth.CanEditEntry(u, e.AuthorID, e.Status)
}

func registerLivePreviewRoutes(adm fiber.Router, d Deps) {
	adm.Put("/entries/:id/live-preview", auth.Require(auth.CapEntriesRead), auth.RequireAny(auth.CapEntriesEditOwn, auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		// The draft ends with the browser session that sent it; a token has
		// no session to end with.
		sess, ok := auth.SessionFromContext(c)
		if !ok || sess == nil {
			return fiber.NewError(fiber.StatusForbidden, "live preview needs a signed-in browser session")
		}
		e, err := d.Store.GetForEdit(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !canLivePreview(u, e) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		if len(c.Body()) > livepreview.MaxDraftBytes {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "the draft is too large for a live preview")
		}
		in, err := bindEntryInput(c)
		if err != nil {
			return err
		}
		if _, err := content.WithDraft(e, in); err != nil {
			return err
		}
		revision := livePreviewRevision(c.Get(LivePreviewRevisionHeader))
		token, expires, err := d.LivePreviews.Put(sess.ID, u.ID, id, in, len(c.Body()), revision)
		if errors.Is(err, livepreview.ErrFull) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "live preview is busy; try again shortly")
		}
		if err != nil {
			return err
		}
		url := absolutePublicURL(publicAPISiteURL(d.SiteURL), "/preview/"+token+"/")
		return sendData(c, fiber.StatusOK, livePreview{Token: token, URL: url, ExpiresAt: expires})
	})
}

// livePreviewRevision reads the pane's send counter. A missing or bad number,
// one out of range included, counts as 0, which never replaces a draft that
// carries one.
func livePreviewRevision(header string) int64 {
	revision, err := strconv.ParseInt(header, 10, 64)
	if err != nil {
		return 0
	}
	return revision
}

// openLivePreview answers the renderer for a live preview token: the entry's
// working copy with the editor's unsaved fields, or the theme an administrator
// is trying out. It answers 401 once the session that sent the draft has ended,
// so the frame shows a sign-in prompt, and 403 once its user may no longer edit
// the entry or change the theme.
func openLivePreview(c fiber.Ctx, d Deps, token string) error {
	draft, err := d.LivePreviews.Open(token)
	if errors.Is(err, livepreview.ErrNotFound) {
		return fiber.NewError(fiber.StatusNotFound, "not found")
	}
	if err != nil {
		return err
	}
	u, err := d.Auth.ActiveSessionUser(c.Context(), draft.SessionID)
	if errors.Is(err, auth.ErrInvalidToken) {
		d.LivePreviews.Forget(token)
		return fiber.NewError(fiber.StatusUnauthorized, "sign in to see this preview")
	}
	if err != nil {
		return err
	}
	if draft.Theme != nil {
		if !u.Has(auth.CapSettingsManage) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return c.JSON(fiber.Map{"theme": draft.Theme})
	}
	entry, err := d.Store.GetForEdit(c.Context(), draft.EntryID)
	if err != nil {
		return err
	}
	if entry.Status == "trash" {
		return fiber.NewError(fiber.StatusNotFound, "not found")
	}
	if !canLivePreview(u, entry) {
		return fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	entry, err = content.WithDraft(entry, draft.Input)
	if err != nil {
		return err
	}
	langs, err := d.Store.Languages(c.Context())
	if err != nil {
		return err
	}
	localized := []content.Entry{entry}
	if err := resolveEntryMedia(c.Context(), d.Media, localized, entry.Lang, langs); err != nil {
		return err
	}
	data, err := publicEntries(c.Context(), d, localized, langs, publicAPISiteURL(d.SiteURL))
	if err != nil {
		return err
	}
	return sendData(c, fiber.StatusOK, data[0])
}
