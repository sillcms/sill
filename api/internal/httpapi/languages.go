package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/languages"
)

func registerLanguageRoutes(adm fiber.Router, d Deps) {
	adm.Get("/languages", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Languages.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/languages", auth.Require(auth.CapSettingsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[languages.Input](c)
		if err != nil {
			return err
		}
		l, err := d.Languages.Create(c.Context(), in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: l.Code})
		return sendData(c, fiber.StatusCreated, l)
	})
	adm.Patch("/languages/:code", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		in, err := bindBody[languages.Update](c)
		if err != nil {
			return err
		}
		l, err := d.Languages.Update(c.Context(), c.Params("code"), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, l)
	})
	adm.Get("/translations/summary", auth.Require(auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		summary, err := d.Store.TranslationSummary(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, summary)
	})
}
