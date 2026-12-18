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
		status, err := d.Settings.ClearCache(c.Context(), u.ID, "Cleared the page cache")
		if rl, ok := errors.AsType[settings.CacheClearRateLimitError](err); ok {
			return tooManyRequests(c, 1, rl.RetryAfter, rl.Error())
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, status)
	})
	// Counted per API instance: N instances allow up to N x 10 a minute.
	perUserPurge := auth.NewRateLimiter(10, time.Minute)
	adm.Post("/cache/purge", auth.Require(auth.CapCachePurgePaths), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if ok, retryAfter := perUserPurge.Allow(u.ID.String()); !ok {
			return tooManyRequests(c, 10, retryAfter, "too many cache purges; try again in a minute")
		}
		in, err := bindBody[cachePurgeInput](c)
		if err != nil {
			return err
		}
		if err := d.Settings.PurgePaths(c.Context(), u.ID, in.Paths); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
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
			return tooManyRequests(c, 1, rl.RetryAfter, rl.Error())
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, result)
	})
}

type cachePurgeInput struct {
	Paths []string `json:"paths"`
}

type cdnPurgeInput struct {
	Enabled *bool `json:"enabled"`
}

// tooManyRequests answers 429 for an action allowed limit times a minute.
func tooManyRequests(c fiber.Ctx, limit int, retryAfter time.Duration, msg string) error {
	secs := strconv.Itoa(max(1, int(math.Ceil(retryAfter.Seconds()))))
	c.Set("RateLimit-Limit", strconv.Itoa(limit))
	c.Set("RateLimit-Remaining", "0")
	c.Set("RateLimit-Reset", secs)
	c.Set(fiber.HeaderRetryAfter, secs)
	return fiber.NewError(fiber.StatusTooManyRequests, msg)
}
