// Package httpapi exposes the CMS as one JSON API:
//
//	/api/v1/public/*  read-only, published content, PUBLIC_TOKEN (used by the Astro build)
//	/api/v1/admin/*   reads and writes, per-user cms_ API tokens or a session cookie, with role capabilities
package httpapi

import (
	"crypto/subtle"
	"net"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/health"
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
	var readyCheck health.Check
	if d.Pool != nil {
		readyCheck = d.Pool.Ping
	}
	app.Get("/readyz", health.Ready(readyCheck))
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
	registerPublicEntryRoutes(pub, d)

	registerLoginRoutes(app, d)
	adm := app.Group("/api/v1/admin", auth.Middleware(d.Auth))
	registerSessionRoutes(adm, d)
	registerRedirectRoutes(pub, adm, d)
	registerRevisionRoutes(pub, adm, d)
	registerDraftRoutes(adm, d)
	registerMediaRoutes(pub, adm, d)
	registerMenuRoutes(pub, adm, d)
	registerTermRoutes(pub, adm, d)
	registerSettingsRoutes(pub, adm, d)
	registerWebhookRoutes(adm, d)
	registerEntryRoutes(adm, d)
	registerDeployRoutes(adm, d)
	registerUserRoutes(adm, d)
	registerTokenRoutes(adm, d)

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
