package httpapi

import (
	"errors"
	"math"
	"strconv"
	"time"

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
			return tooManyRequests(c, rl.RetryAfter, rl.Error())
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, status)
	})
	adm.Put("/cache/cdn", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		in, err := bindBody[cdnPurgeInput](c)
		if err != nil {
			return err
		}
		if in.Enabled == nil {
			return settings.ValidationError{Msg: "enabled is required", Field: "enabled"}
		}
		u, _ := auth.UserFromContext(c)
		status, err := d.Settings.SetCDNPurge(c.Context(), u.ID, *in.Enabled)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, status)
	})
	adm.Post("/cache/cdn/test", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		result, err := d.Settings.TestCDN(c.Context(), u.ID)
		if rl, ok := errors.AsType[settings.CDNTestRateLimitError](err); ok {
			return tooManyRequests(c, rl.RetryAfter, rl.Error())
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, result)
	})
}

type cdnPurgeInput struct {
	Enabled *bool `json:"enabled"`
}

// tooManyRequests answers 429 for a once-a-minute action.
func tooManyRequests(c fiber.Ctx, retryAfter time.Duration, msg string) error {
	secs := strconv.Itoa(max(1, int(math.Ceil(retryAfter.Seconds()))))
	c.Set("RateLimit-Limit", "1")
	c.Set("RateLimit-Remaining", "0")
	c.Set("RateLimit-Reset", secs)
	c.Set(fiber.HeaderRetryAfter, secs)
	return fiber.NewError(fiber.StatusTooManyRequests, msg)
}
