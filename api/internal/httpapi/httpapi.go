// Package httpapi exposes the CMS as one JSON API:
//
//	/api/v1/public/*  read-only, published content, PUBLIC_TOKEN (used by the Astro build)
//	/api/v1/admin/*   reads and writes, per-user cms_ API tokens or a session cookie, with role capabilities
package httpapi

import (
	"crypto/subtle"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/mcpserver"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
	"gocms/api/internal/webhooks"
	"gocms/api/openapi"
)

type Deps struct {
	Pool          *pgxpool.Pool
	Store         *content.Store
	Redirects     *redirects.Store
	Auth          *auth.Store
	Deploys       *deploy.Notifier
	PublicToken   string
	SiteURL       string
	Media         *media.Store
	MediaMaxBytes int64
	LogRequests   bool
	Menus         *menus.Store
	Terms         *terms.Store
	Settings      *settings.Store
	// SiteSettings serves the renderer; an in-memory cache when the page cache is.
	SiteSettings settings.PublicSource
	Webhooks     *webhooks.Store
	// TrustedProxies decides which X-Forwarded-For hops count when limiting
	// logins by client address.
	TrustedProxies []*net.IPNet
}

// minUploadRate is the slowest upload, in bytes per second, that still fits
// in the read deadline.
const minUploadRate = 32 << 10

func readTimeout(bodyLimit int) time.Duration {
	return max(60*time.Second, time.Duration(bodyLimit/minUploadRate)*time.Second)
}

func New(d Deps) *fiber.App {
	bodyLimit := 4 << 20
	if d.MediaMaxBytes > 0 {
		bodyLimit = int(d.MediaMaxBytes + 64<<10)
	}
	app := fiber.New(fiber.Config{
		Immutable:    true, // fasthttp reuses buffers; keep strings valid after the handler
		BodyLimit:    bodyLimit,
		ErrorHandler: errorHandler,
		// The read deadline covers the whole body, so it grows with the upload limit.
		ReadTimeout:  readTimeout(bodyLimit),
		WriteTimeout: 2 * time.Minute,
		IdleTimeout:  60 * time.Second,
	})
	app.Use(recoverMiddleware())
	app.Use(requestIDMiddleware)

	if d.LogRequests {
		app.Use(logging.RequestLogger())
	}

	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.All("/mcp", adaptor.HTTPHandler(mcpserver.NewHandler(mcpserver.Deps{
		Auth:         d.Auth,
		Store:        d.Store,
		Redirects:    d.Redirects,
		Media:        d.Media,
		Menus:        d.Menus,
		Terms:        d.Terms,
		MaxBodyBytes: int64(bodyLimit),
	})))

	app.Get("/api/v1/openapi.json", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
		return c.Send(openapi.Admin)
	})
	registerPublicAPIRoutes(app, d)

	pub := app.Group("/api/v1/public", bearer(d.PublicToken))
	pub.Get("/languages", func(c fiber.Ctx) error {
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": langs})
	})
	pub.Get("/entries", func(c fiber.Ctx) error {
		if c.Query("limit") != "" || c.Query("offset") != "" {
			limit, offset, err := listPage(c)
			if err != nil {
				return err
			}
			list, err := d.Store.ListPublishedPage(c.Context(), c.Query("lang"), c.Query("type"), limit, offset)
			if err != nil {
				return err
			}
			counts, err := d.Store.PublishedCounts(c.Context(), c.Query("type"))
			if err != nil {
				return err
			}
			return c.JSON(fiber.Map{"data": list, "counts": counts})
		}
		list, err := d.Store.ListPublished(c.Context(), c.Query("lang"), c.Query("type"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	pub.Get("/entries/:type/:lang/:slug", func(c fiber.Ctx) error {
		e, tr, err := d.Store.GetPublished(c.Context(), c.Params("type"), c.Params("lang"), c.Params("slug"))
		if err != nil {
			return err
		}
		termList, err := d.Terms.SummariesForEntry(c.Context(), e.ID)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e, "translations": tr, "terms": termList})
	})

	registerLoginRoutes(app, d)
	adm := app.Group("/api/v1/admin", auth.Middleware(d.Auth))
	registerSessionRoutes(adm, d)
	registerRedirectRoutes(pub, adm, d)
	registerRevisionRoutes(pub, adm, d)
	registerMediaRoutes(pub, adm, d)
	registerMenuRoutes(pub, adm, d)
	registerTermRoutes(pub, adm, d)
	registerSettingsRoutes(pub, adm, d)
	registerWebhookRoutes(adm, d)

	adm.Get("/entries", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		f := content.ListFilter{Limit: limit, Offset: offset}
		if !u.Has(auth.CapEntriesEditAny) {
			f.AuthorID = &u.ID
		}
		list, err := d.Store.ListAll(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Get("/entries/:id", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := idParam(c)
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
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Post("/entries", auth.Require(auth.CapEntriesCreate), func(c fiber.Ctx) error {
		var in content.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.Create(c.Context(), in, u)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": e})
	})
	adm.Put("/entries/:id", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in content.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanEditEntry(u, current.AuthorID, current.Status) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		e, err := d.Store.Update(c.Context(), id, in, u)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Post("/entries/:id/status", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var body struct {
			Status    string     `json:"status"`
			PublishAt *time.Time `json:"publish_at"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanPublishEntry(u, current.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		e, err := d.Store.SetStatus(c.Context(), id, body.Status, body.PublishAt)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Delete("/entries/:id", auth.Require(auth.CapEntriesDeleteOwn), func(c fiber.Ctx) error {
		id, err := idParam(c)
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
		if err := d.Store.Delete(c.Context(), id, u); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		list, err := deploy.Recent(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Post("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		if err := d.Deploys.Trigger(c.Context()); err != nil {
			if errors.Is(err, deploy.ErrHookNotConfigured) {
				return fiber.NewError(fiber.StatusConflict, err.Error())
			}
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})

	adm.Get("/users", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		users, err := d.Auth.ListUsers(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": users})
	})
	adm.Post("/users", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		var in struct {
			Email string `json:"email"`
			Name  string `json:"name"`
			Role  string `json:"role"`
		}
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		role, err := auth.ParseRole(in.Role)
		if err != nil {
			return err
		}
		u, err := d.Auth.CreateUser(c.Context(), in.Email, in.Name, role)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": u})
	})
	adm.Put("/users/:id/role", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in struct {
			Role string `json:"role"`
		}
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		role, err := auth.ParseRole(in.Role)
		if err != nil {
			return err
		}
		u, err := d.Auth.UpdateUserRole(c.Context(), id, role)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": u})
	})
	adm.Delete("/users/:id", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		if err := d.Auth.DeleteUser(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/users/:id/tokens", auth.Require(auth.CapTokensManageAny), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		tokens, err := d.Auth.ListTokens(c.Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": tokens})
	})
	adm.Delete("/users/:id/tokens", auth.Require(auth.CapTokensManageAny), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		if err := d.Auth.RevokeAllTokens(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/tokens", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		tokens, err := d.Auth.ListTokens(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": tokens})
	})
	adm.Post("/tokens", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		var in struct {
			Name      string     `json:"name"`
			ExpiresAt *time.Time `json:"expires_at"`
		}
		if len(c.Body()) != 0 {
			if err := c.Bind().Body(&in); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
			}
		}
		u, _ := auth.UserFromContext(c)
		plaintext, tok, err := d.Auth.CreateToken(c.Context(), u.ID, in.Name, in.ExpiresAt)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": createdToken{Token: tok, Plaintext: plaintext}})
	})
	adm.Delete("/tokens/:id", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Auth.RevokeToken(c.Context(), u.ID, id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	return app
}

// bearer accepts any of the given tokens, compared in constant time.
func bearer(tokens ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		got, ok := strings.CutPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ")
		if ok {
			for _, t := range tokens {
				if subtle.ConstantTimeCompare([]byte(got), []byte(t)) == 1 {
					return c.Next()
				}
			}
		}
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
}

type createdToken struct {
	auth.Token
	Plaintext string `json:"token"`
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	return id, nil
}
