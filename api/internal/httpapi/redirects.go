package httpapi

import (
	"bytes"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
)

func registerRedirectRoutes(adm fiber.Router, d Deps) {
	adm.Get("/redirects", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		f := redirects.Filter{Query: c.Query("q"), Match: c.Query("match"), Limit: limit, Offset: offset}
		if raw := c.Query("type"); raw != "" {
			if f.Status, err = strconv.Atoi(raw); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "type must be an integer")
			}
		}
		list, totals, err := d.Redirects.ListPage(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "totals": totals})
	})
	adm.Get("/redirects/suggestions", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		list, err := d.Redirects.Suggestions(c.Context(), limit)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Get("/redirects/export", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		var buf bytes.Buffer
		if err := d.Redirects.WriteCSV(c.Context(), &buf); err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="redirects.csv"`)
		return c.Send(buf.Bytes())
	})
	adm.Post("/redirects", auth.Require(auth.CapRedirectsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		saved, err := d.Redirects.Create(c.Context(), in, currentUserID(c))
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": saved.Redirect, "check": saved.Check})
	})
	adm.Post("/redirects/test", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		in, err := bindBody[redirects.TestInput](c)
		if err != nil {
			return err
		}
		res, err := d.Redirects.Test(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, res)
	})
	adm.Post("/redirects/import", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		rows, err := redirects.ParseCSV(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		results, err := d.Redirects.Import(c.Context(), rows, currentUserID(c), c.Query("dry_run") == "true")
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, results)
	})
	adm.Post("/redirects/bulk", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		type bulkInput struct {
			Redirects []redirects.Input `json:"redirects"`
			DryRun    bool              `json:"dry_run"`
		}
		in, err := bindBody[bulkInput](c)
		if err != nil {
			return err
		}
		results, err := d.Redirects.Import(c.Context(), in.Redirects, currentUserID(c), in.DryRun)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, results)
	})
	adm.Put("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		saved, err := d.Redirects.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": saved.Redirect, "check": saved.Check})
	})
	adm.Delete("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Redirects.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/not-found", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		list, err := d.Redirects.ListNotFound(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
}

func currentUserID(c fiber.Ctx) *uuid.UUID {
	u, ok := auth.UserFromContext(c)
	if !ok {
		return nil
	}
	return &u.ID
}
