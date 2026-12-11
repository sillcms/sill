package httpapi

import (
	"errors"
	"math"
	"strconv"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/settings"
)

func registerCacheRoutes(adm fiber.Router, d Deps) {
	adm.Get("/cache", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		status, err := d.Settings.CacheStatus(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, status)
	})
	adm.Post("/cache/clear", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		status, err := d.Settings.ClearCache(c.Context(), u.ID)
		if rl, ok := errors.AsType[settings.CacheClearRateLimitError](err); ok {
			secs := strconv.Itoa(max(1, int(math.Ceil(rl.RetryAfter.Seconds()))))
			c.Set("RateLimit-Limit", "1")
			c.Set("RateLimit-Remaining", "0")
			c.Set("RateLimit-Reset", secs)
			c.Set(fiber.HeaderRetryAfter, secs)
			return fiber.NewError(fiber.StatusTooManyRequests, rl.Error())
		}
		if err != nil {
			return err
		}
		reset := strconv.Itoa(max(1, int(math.Ceil(d.Settings.CacheClearCooldownDuration().Seconds()))))
		c.Set("RateLimit-Limit", "1")
		c.Set("RateLimit-Remaining", "0")
		c.Set("RateLimit-Reset", reset)
		return sendData(c, fiber.StatusAccepted, status)
	})
}
