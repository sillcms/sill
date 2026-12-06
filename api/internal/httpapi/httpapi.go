// Package httpapi exposes the CMS as one JSON API:
//
//	/api/v1/public/*  read-only, published content, PUBLIC_TOKEN (used by the Astro build)
//	/api/v1/admin/*   reads and writes, ADMIN_TOKEN (admin app, CLI, agents)
//
// Bearer tokens are the scaffold's stand-in for real users, roles and
// capabilities (to be ported from Eventimio's auth).
package httpapi

import (
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

type Deps struct {
	Pool        *pgxpool.Pool
	Store       *content.Store
	Redirects   *redirects.Store
	Deploys     *deploy.Notifier
	AdminToken  string
	PublicToken string
}

func New(d Deps) *fiber.App {
	app := fiber.New(fiber.Config{
		Immutable:    true, // fasthttp reuses buffers; keep strings valid after the handler
		BodyLimit:    4 << 20,
		ErrorHandler: errorHandler,
	})

	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })

	pub := app.Group("/api/v1/public", bearer(d.PublicToken, d.AdminToken))
	pub.Get("/languages", func(c fiber.Ctx) error {
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": langs})
	})
	pub.Get("/entries", func(c fiber.Ctx) error {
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
		return c.JSON(fiber.Map{"data": e, "translations": tr})
	})

	adm := app.Group("/api/v1/admin", bearer(d.AdminToken))
	registerRedirectRoutes(pub, adm, d)

	adm.Get("/entries", func(c fiber.Ctx) error {
		list, err := d.Store.ListAll(c.Context())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Get("/entries/:id", func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		e, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Post("/entries", func(c fiber.Ctx) error {
		var in content.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		e, err := d.Store.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": e})
	})
	adm.Put("/entries/:id", func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in content.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		e, err := d.Store.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Post("/entries/:id/status", func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var body struct {
			Status string `json:"status"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		e, err := d.Store.SetStatus(c.Context(), id, body.Status)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": e})
	})
	adm.Delete("/entries/:id", func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		if err := d.Store.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/deploys", func(c fiber.Ctx) error {
		list, err := deploy.Recent(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Post("/deploys", func(c fiber.Ctx) error {
		if err := d.Deploys.Trigger(c.Context()); err != nil {
			return fiber.NewError(fiber.StatusConflict, err.Error())
		}
		return c.SendStatus(fiber.StatusAccepted)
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

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	return id, nil
}

// errorHandler maps known errors to status codes and hides everything else.
func errorHandler(c fiber.Ctx, err error) error {
	code, msg := fiber.StatusInternalServerError, "internal error"
	var fe *fiber.Error
	var ve content.ValidationError
	var rve redirects.ValidationError
	switch {
	case errors.As(err, &fe):
		code, msg = fe.Code, fe.Message
	case errors.As(err, &ve):
		code, msg = fiber.StatusUnprocessableEntity, ve.Msg
	case errors.As(err, &rve):
		code, msg = fiber.StatusUnprocessableEntity, rve.Msg
	case errors.Is(err, content.ErrNotFound), errors.Is(err, redirects.ErrNotFound):
		code, msg = fiber.StatusNotFound, "not found"
	case errors.Is(err, content.ErrConflict), errors.Is(err, redirects.ErrConflict):
		code, msg = fiber.StatusConflict, err.Error()
	default:
		// Log the cause server-side; never send it to the client.
		c.App().Server().Logger.Printf("request %s %s: %v", c.Method(), c.Path(), err)
	}
	return c.Status(code).JSON(fiber.Map{"error": msg})
}
