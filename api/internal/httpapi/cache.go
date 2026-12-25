package httpapi

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
)

func registerCacheRoutes(adm fiber.Router, d Deps) {
	adm.Get("/cache", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		status, err := d.Settings.CacheStatus(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, status)
	})
	adm.Get("/cache/stats", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		hours, err := statsHours(c)
		if err != nil {
			return err
		}
		mode, err := d.Settings.RenderMode(c.Context())
		if err != nil {
			return err
		}
		out := cacheStats{PageCache: "on"}
		switch {
		case mode == settings.RenderStatic:
			out.PageCache = "static"
		case d.CacheOff:
			out.PageCache = "off"
		}
		stats, err := d.CacheHits.Stats(c.Context(), hours)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		counts := u.Has(auth.CapIntegrationsRead)
		out.Hours = stats.Hours
		out.Current, out.Previous = newCachePeriod(stats.Current, counts), newCachePeriod(stats.Previous, counts)
		return sendData(c, fiber.StatusOK, out)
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
	adm.Post("/cache/purge", auth.Require(auth.CapCachePurgePaths),
		limitBy(perUserPurge, byUser, "too many cache purges; try again in a minute"), func(c fiber.Ctx) error {
			u, _ := auth.UserFromContext(c)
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

// cacheStats says with PageCache why the counts can be empty: "off", or
// "static" when built files answer visitors instead of the page cache.
type cacheStats struct {
	Hours     int         `json:"hours"`
	Current   cachePeriod `json:"current"`
	Previous  cachePeriod `json:"previous"`
	PageCache string      `json:"page_cache"`
}

// minRateRequests is the fewest page requests of a period that a caller without
// the counts gets a rate for.
const minRateRequests = 100

// cachePeriod has the counts only for a caller with integrations:read, which
// the page views in the analytics reports need too.
type cachePeriod struct {
	Hits    *int64   `json:"hits,omitempty"`
	Misses  *int64   `json:"misses,omitempty"`
	HitRate *float64 `json:"hit_rate"`
}

func newCachePeriod(p sitecache.HitPeriod, counts bool) cachePeriod {
	if counts {
		return cachePeriod{Hits: &p.Hits, Misses: &p.Misses, HitRate: p.HitRate}
	}
	if p.HitRate == nil || p.Hits+p.Misses < minRateRequests {
		return cachePeriod{}
	}
	// The exact rate of a quiet site gives its counts away: 0.98039… is 50 of 51.
	percent := math.Round(*p.HitRate*100) / 100
	return cachePeriod{HitRate: &percent}
}

// statsHours reads the length of one period from ?hours= or ?days=, 24 hours
// by default.
func statsHours(c fiber.Ctx) (int, error) {
	name, limit, unit := "hours", sitecache.MaxHitHours, 1
	raw := c.Query("hours")
	if days := c.Query("days"); days != "" {
		if raw != "" {
			return 0, settings.ValidationError{Msg: "send hours or days, not both", Field: "days"}
		}
		name, limit, unit, raw = "days", sitecache.MaxHitHours/24, 24, days
	}
	if raw == "" {
		return 24, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > limit {
		return 0, settings.ValidationError{Msg: fmt.Sprintf("%s must be 1 to %d", name, limit), Field: name}
	}
	return n * unit, nil
}

type cachePurgeInput struct {
	Paths []string `json:"paths"`
}

type cdnPurgeInput struct {
	Enabled *bool `json:"enabled"`
}

// tooManyRequests answers 429 for an action allowed limit times a minute.
func tooManyRequests(c fiber.Ctx, limit int, retryAfter time.Duration, msg string) error {
	setRateLimitHeaders(c, limit, auth.RateLimitDecision{ResetAfter: retryAfter})
	return refuseRateLimited(c, retryAfter, msg)
}
