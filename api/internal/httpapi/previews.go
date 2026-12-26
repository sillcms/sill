package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/previews"
)

type createdPreviewLink struct {
	previews.Link
	Token string `json:"token"`
	URL   string `json:"url"`
}

// previewEntry reads the entry of a preview-link route and checks that the
// caller may see it. With create set, the caller must be able to
// publish the entry, or be its author and able to edit it: a share link makes
// unpublished content public, and an author may show their own draft.
func previewEntry(c fiber.Ctx, d Deps, create bool) (content.Entry, error) {
	id, err := uuidParam(c, "id")
	if err != nil {
		return content.Entry{}, err
	}
	e, err := d.Store.Get(c.Context(), id)
	if err != nil {
		return content.Entry{}, err
	}
	u, _ := auth.UserFromContext(c)
	allowed := auth.CanAccessEntry(u, e.AuthorID)
	if create {
		allowed = auth.CanPreviewEntry(u, e.AuthorID, e.Status)
	}
	if !allowed {
		return content.Entry{}, fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	return e, nil
}

func registerPreviewRoutes(adm fiber.Router, d Deps) {
	adm.Get("/entries/:id/preview-links", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		e, err := previewEntry(c, d, false)
		if err != nil {
			return err
		}
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		list, err := d.Previews.List(c.Context(), e.ID, limit, func(creator *auth.User) bool {
			return auth.PreviewLinkOpens(creator, e.AuthorID, e.Status)
		})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/entries/:id/preview-links", auth.RequireAny(auth.CapEntriesPublishOwn, auth.CapEntriesPublishAny, auth.CapEntriesEditOwn, auth.CapEntriesEditAny), idempotentCreate(d), func(c fiber.Ctx) error {
		e, err := previewEntry(c, d, true)
		if err != nil {
			return err
		}
		type input struct {
			ExpiresAt *time.Time `json:"expires_at"`
		}
		var in input
		if len(c.Body()) > 0 {
			if in, err = bindBody[input](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		link, token, err := d.Previews.Create(c.Context(), e.ID, u, in.ExpiresAt)
		if err != nil {
			return err
		}
		url := absolutePublicURL(publicAPISiteURL(d.SiteURL), "/preview/"+token+"/")
		noteAudit(c, auditNote{ObjectID: link.ID.String()})
		return sendData(c, fiber.StatusCreated, createdPreviewLink{Link: link, Token: token, URL: url})
	})
	adm.Delete("/entries/:id/preview-links/:linkId", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		e, err := previewEntry(c, d, false)
		if err != nil {
			return err
		}
		linkID, err := uuidParam(c, "linkId")
		if err != nil {
			return err
		}
		link, err := d.Previews.Revoke(c.Context(), e.ID, linkID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, link)
	})
}

// registerRendererPreviewRoute serves the renderer, which resolves a share
// link's token into the entry to draw. The front door does not forward this
// route; visitors reach a preview only as a rendered page. The token travels
// in the body so no request log records it.
func registerRendererPreviewRoute(api fiber.Router, d Deps) {
	api.Post("/preview", func(c fiber.Ctx) error {
		type input struct {
			Token string `json:"token"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		if livepreview.IsToken(in.Token) {
			return openLivePreview(c, d, in.Token)
		}
		target, err := d.Previews.Open(c.Context(), in.Token)
		if errors.Is(err, previews.ErrExpired) {
			return fiber.NewError(fiber.StatusGone, "this preview link has expired")
		}
		if err != nil {
			return err
		}
		if target.ReleaseID != nil {
			return releasePreview(c, d, *target.ReleaseID, target.Creator)
		}
		entryID := *target.EntryID
		entry, err := d.Store.GetForEdit(c.Context(), entryID)
		if err != nil {
			return err
		}
		if !auth.PreviewLinkOpens(target.Creator, entry.AuthorID, entry.Status) {
			return previews.ErrNotFound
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
	})
}

// releasePreview answers a release link: data is the first entry, as for an
// entry link, and entries lists every entry in the release with its pinned
// content, as it will look once the release is published. It lists only what
// the link's creator may still preview.
func releasePreview(c fiber.Ctx, d Deps, releaseID uuid.UUID, creator *auth.User) error {
	list, err := d.Releases.PreviewEntries(c.Context(), releaseID, creator)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return previews.ErrNotFound
	}
	langs, err := d.Store.Languages(c.Context())
	if err != nil {
		return err
	}
	if err := resolveEntryMedia(c.Context(), d.Media, list, "", langs); err != nil {
		return err
	}
	data, err := publicEntries(c.Context(), d, list, langs, publicAPISiteURL(d.SiteURL))
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": data[0], "entries": data})
}
