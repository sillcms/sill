package httpapi

import (
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

// newRateLimiter counts perMinute requests per key each minute. Zero or less
// returns nil, which limitBy treats as no limit.
func newRateLimiter(perMinute int) *auth.RateLimiter {
	if perMinute <= 0 {
		return nil
	}
	return auth.NewRateLimiter(perMinute, time.Minute)
}

// limitBy counts each request against l under the key key returns, sets the
// RateLimit-* headers on the ones it passes and refuses the rest with 429. A nil
// limiter lets everything through. It runs in memory, so each API process counts
// on its own.
func limitBy(l *auth.RateLimiter, key func(fiber.Ctx) string, msg string) fiber.Handler {
	if l == nil {
		return func(c fiber.Ctx) error { return c.Next() }
	}
	return func(c fiber.Ctx) error {
		decision := l.Decide(key(c))
		if !decision.Allowed {
			setRateLimitHeaders(c, l.Max, decision)
			return refuseRateLimited(c, decision.RetryAfter, msg)
		}
		setRateLimitHeaders(c, l.Max, decision)
		return c.Next()
	}
}

// unlessFromSite runs limit except on requests from the site's own front door
// and renderer, which the door already limits per visitor. Without the key, a
// direct caller is limited as usual.
func unlessFromSite(d Deps, limit fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		if sitecache.FromSite(c, d.SiteKey) {
			return c.Next()
		}
		return limit(c)
	}
}

// byClient keys by the client address behind the trusted proxies.
func byClient(d Deps) func(fiber.Ctx) string {
	return func(c fiber.Ctx) string { return sitecache.ClientKey(c, d.TrustedProxies) }
}

// byUser keys by the signed-in user, so it belongs after auth.Require.
func byUser(c fiber.Ctx) string {
	u, ok := auth.UserFromContext(c)
	if !ok {
		return "anonymous"
	}
	return u.ID.String()
}

func setRateLimitHeaders(c fiber.Ctx, limit int, decision auth.RateLimitDecision) {
	c.Set("RateLimit-Limit", strconv.Itoa(limit))
	c.Set("RateLimit-Remaining", strconv.Itoa(decision.Remaining))
	c.Set("RateLimit-Reset", strconv.Itoa(int(math.Ceil(decision.ResetAfter.Seconds()))))
}

// refuseRateLimited is the one 429 every limited route answers with.
func refuseRateLimited(c fiber.Ctx, retryAfter time.Duration, msg string) error {
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(max(1, int(math.Ceil(retryAfter.Seconds())))))
	return fiber.NewError(fiber.StatusTooManyRequests, msg)
}
