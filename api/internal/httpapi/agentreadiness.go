package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/agentreadiness"
	"gocms/api/internal/auth"
)

// readinessCooldown is the least time between two runs, so a loop of reruns
// cannot hammer the public site.
const readinessCooldown = time.Minute

func registerAgentReadinessRoutes(adm fiber.Router, d Deps) {
	runner := agentreadiness.NewRunner(d.ReadinessLocal)
	// One site, so one shared cooldown rather than one per caller. It is spent
	// inside Run, once the address is accepted, so a refused address or a
	// failed request does not use the minute.
	cooldown := auth.NewRateLimiter(1, readinessCooldown)

	adm.Post("/agent-readiness/run", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		res, err := runner.Run(c.Context(), d.SiteURL, func() error {
			decision := cooldown.Decide("run")
			setRateLimitHeaders(c, cooldown.Max, decision)
			if !decision.Allowed {
				return refuseRateLimited(c, decision.RetryAfter,
					"the readiness check ran a moment ago; try again after the time in Retry-After")
			}
			return nil
		})
		var addr agentreadiness.AddressError
		switch {
		case errors.As(err, &addr):
			return fiber.NewError(fiber.StatusConflict, err.Error())
		case errors.Is(err, agentreadiness.ErrSite):
			return fiber.NewError(fiber.StatusUnprocessableEntity, err.Error())
		case err != nil:
			return err
		}
		return sendData(c, fiber.StatusOK, res)
	})
	adm.Get("/agent-readiness", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		res := runner.Last()
		if res == nil {
			return fiber.NewError(fiber.StatusNotFound, "the readiness check has not run yet")
		}
		return sendData(c, fiber.StatusOK, res)
	})
}
