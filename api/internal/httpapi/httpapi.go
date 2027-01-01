// Package httpapi exposes the CMS JSON API: /api/public/v1 reads published
// content anonymously, and /api/v1/admin reads and writes with per-user cms_
// API tokens or a session cookie, with role capabilities.
package httpapi

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/analytics"
	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/botauth"
	"gocms/api/internal/comments"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/exports"
	"gocms/api/internal/globals"
	"gocms/api/internal/health"
	"gocms/api/internal/importer"
	"gocms/api/internal/integrations"
	"gocms/api/internal/languages"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/logging"
	"gocms/api/internal/mcpserver"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/metrics"
	"gocms/api/internal/model"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/notifications"
	"gocms/api/internal/previews"
	"gocms/api/internal/redirects"
	"gocms/api/internal/releases"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/terms"
	"gocms/api/internal/webhooks"
	"gocms/api/openapi"
)

type Deps struct {
	NetworkAccess         *netaccess.Follower
	NetworkAccessStore    *netaccess.Store
	NetworkAccessCounter  *netaccess.Counter
	NetworkAccessSubjects *subjects.Lookup
	NetworkAccessOff      bool
	// NetworkGateway checks signed Cloudflare Access or Google IAP passes.
	NetworkGateway *gateway.Verifier
	Metrics        *metrics.Instruments
	Pool           *pgxpool.Pool
	Store          *content.Store
	Comments       *comments.Store
	Releases       *releases.Store
	Redirects      *redirects.Store
	Auth           *auth.Store
	Deploys        *deploy.Notifier
	DeployHooks    *deploy.HookStore
	SiteURL        string
	// RenderOrigin is the renderer's internal address (RENDER_ORIGIN_URL),
	// where the admin's section styles are read.
	RenderOrigin string
	// SectionStyles is the process's short memory of that answer; the
	// settings-change listener forgets it. Nil gets a fresh one.
	SectionStyles *SectionStylesCache
	// SiteName is the renderer's fallback site name (SITE_NAME).
	SiteName      string
	Media         *media.Store
	MediaMaxBytes int64
	LogRequests   logging.RequestLog
	Menus         *menus.Store
	Globals       *globals.Store
	Terms         *terms.Store
	Settings      *settings.Store
	Languages     *languages.Store
	Integrations  *integrations.Store
	Email         *emailsettings.Store
	Backups       *backups.Store
	Exports       *exports.Store
	SiteZips      *deploy.SiteZipStore
	Imports       *importer.Store
	// ImportMaxBytes caps one WXR upload; zero uses importer.MaxWXRBytes. It
	// exists so tests can exercise the oversize rejection without a large file.
	ImportMaxBytes int64
	// SiteSettings serves the renderer; an in-memory cache when the page cache is.
	SiteSettings settings.PublicSource
	// SettingsCache is the in-memory settings snapshot the purge listener
	// reloads. Public entry reads take the language fallback rules from it.
	SettingsCache settings.PublicSource
	Webhooks      *webhooks.Store
	Previews      *previews.Store
	// LivePreviews holds the editor's unsaved drafts for the live preview;
	// nil gets a fresh in-memory store.
	LivePreviews *livepreview.Store
	// TrustedProxies decides which X-Forwarded-For hops count when limiting
	// logins by client address.
	TrustedProxies []*net.IPNet
	// PublicSearchRate, AdminSearchRate and EntrySaveRate are the requests a
	// minute one client (public search) or one user may send; zero is no limit.
	PublicSearchRate int
	// SiteKey marks requests from the site's own front door and renderer (see
	// sitecache.FromSite). The door limits public search per visitor, so the
	// API's per-client public-search limit skips them. Empty marks none.
	SiteKey string
	// NetworkKey proves that the front door already applied the network rule to
	// an OAuth request. Unlike SiteKey, it never leaves the process.
	NetworkKey      string
	AdminSearchRate int
	EntrySaveRate   int
	// entrySaves counts EntrySaveRate per user. New makes it, so that the admin
	// routes and /mcp share it.
	entrySaves *auth.RateLimiter
	// TwoFactorEnabled exposes the two-step verification endpoints. The auth
	// store is configured separately because its secrets are only needed then.
	TwoFactorEnabled bool
	// Reauth limits how often one user may prove who they are with the current
	// password or a two-step code. All routes that ask share it, so guesses over
	// several of them count together; nil gets ten in 15 minutes.
	Reauth *auth.RateLimiter
	// PasskeysEnabled exposes the passkey endpoints. The auth store carries
	// the WebAuthn relying-party configuration.
	PasskeysEnabled bool
	Notifications   *notifications.Store
	Events          *adminevents.Hub
	// EventHeartbeat and EventMaxLifetime override the SSE stream timers in
	// tests; zero uses the 15s and 90s defaults.
	EventHeartbeat   time.Duration
	EventMaxLifetime time.Duration
	// CachePing reaches the shared page cache server for the admin health
	// check; nil when the page cache is in memory or off.
	CachePing health.Check
	// CacheOff is set when PAGE_CACHE=off, so the health check reports no
	// cache instead of an in-memory one.
	CacheOff bool
	// AnalyticsAPIKeySet is true when the operator configured ANALYTICS_API_KEY.
	// The key itself is never handed to the API.
	AnalyticsAPIKeySet bool
	// Analytics serves the stored visit reports.
	Analytics *analytics.Store
	// Audit records successful admin writes; New makes one when Pool is set.
	Audit *audit.Store
	// ReadinessLocal lets the readiness check run against a private
	// or loopback SITE_URL, for local development.
	ReadinessLocal bool
	// SignedBots is the record the front door writes its verified bots to.
	SignedBots *botauth.SeenStore
	// CacheHits reads the page cache counts that every front door writes.
	CacheHits *sitecache.HitCounter
	// CommentTokens signs the visitor comment form tokens. nil makes the form
	// routes fail closed; production wires it from the session encryption secret.
	CommentTokens *comments.TokenSigner
	// ContentModel is the checked model from the types package.
	ContentModel *model.Model
	// CloudflarePagesProject and CloudflarePagesOutputDir report the Pages
	// upload state on /deploys/live when the pages publisher is configured.
	CloudflarePagesProject   string
	CloudflarePagesOutputDir string
	// HostConnections stores the one host connection the admin manages. Nil
	// keeps only the routes' guards; production wires it with the session key.
	HostConnections hostConnectionStore
	// PublishingHosts are the host implementations by kind; nil uses the real
	// ones, and tests replace them so no credential leaves the machine.
	PublishingHosts map[string]deploy.Host
	// PublishingHostEnv describes the operator-configured connection that wins
	// over the stored one, or nil when the environment has no complete one or
	// the pages publisher is off.
	PublishingHostEnv *deploy.HostEnvironment
	// PublishingUploadsConfigured reports that PUBLISHERS includes the static
	// build and the Pages upload. Without both, connecting another host cannot
	// make an upload run.
	PublishingUploadsConfigured bool
	// Monitoring is this server's OTLP export state and test sender. Nil means
	// the test route sends nothing.
	Monitoring monitoringSource
	// MonitoringConnections stores the one monitoring service connection the
	// admin manages. Nil keeps only the read route.
	MonitoringConnections monitoringConnectionStore
	// MonitoringEnvironment reports that an OTEL endpoint variable chooses the
	// monitoring service, so it wins over the stored connection.
	MonitoringEnvironment bool
	// MonitoringConnectionTester checks a candidate connection. New uses
	// Monitoring when it implements the same check.
	MonitoringConnectionTester monitoringConnectionTester
	// MonitoringTransport is the checked no-proxy transport for a stored
	// monitoring connection; nil refuses private addresses when it dials.
	MonitoringTransport http.RoundTripper
	// MonitoringFollows reports whether this server runs the given version of the
	// stored connection, uuid.Nil for none. Nil means there is nothing to follow.
	MonitoringFollows func(uuid.UUID) bool
}

func New(d Deps) *fiber.App {
	if d.Events == nil {
		d.Events = adminevents.NewHub()
	}
	if d.LivePreviews == nil {
		d.LivePreviews = livepreview.NewStore()
	}
	if d.Reauth == nil {
		d.Reauth = auth.NewRateLimiter(10, 15*time.Minute)
	}
	if d.Audit == nil && d.Pool != nil {
		d.Audit = audit.NewStore(d.Pool)
	}
	if d.Comments == nil && d.Pool != nil {
		var notifier deploy.PublicChangeNotifier = deploy.NotifierFunc(deploy.RecordTagsTx)
		if d.Deploys != nil {
			notifier = d.Deploys
		}
		d.Comments = comments.NewStore(d.Pool, notifier)
	}
	if d.SectionStyles == nil {
		d.SectionStyles = &SectionStylesCache{}
	}
	if d.PublishingHosts == nil {
		d.PublishingHosts = deploy.DefaultPublishingHosts()
	}
	if d.MonitoringConnectionTester == nil {
		if tester, ok := d.Monitoring.(monitoringConnectionTester); ok {
			d.MonitoringConnectionTester = tester
		}
	}
	if d.NetworkAccessSubjects == nil {
		d.NetworkAccessSubjects = subjects.New(d.Auth, func() bool { return d.Backups != nil && d.Backups.ReadsStopped() })
	}
	d.entrySaves = newRateLimiter(d.EntrySaveRate)
	app := fiber.New(fiber.Config{
		Immutable: true, // fasthttp reuses buffers; keep strings valid after the handler
		BodyLimit: MaxRequestBody,
		// Handlers start before the body is read, so an upload can be refused
		// first; admitBody reads every other body.
		StreamRequestBody: true,
		ErrorHandler:      errorHandler,
		ReadTimeout:       requestReadTimeout,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       60 * time.Second,
	})
	markUnreadableRequests(app)
	if d.Metrics != nil {
		app.Use(d.Metrics.HTTP())
	}
	app.Use(recoverMiddleware())
	app.Use(requestIDMiddleware)
	app.Use(admitBodyHeaders(d))

	if d.LogRequests != logging.RequestLogNone {
		app.Use(logging.RequestLogger(d.LogRequests))
	}
	app.Use(networkAccess(d))
	app.Use(admitBody(d))

	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	var readyCheck health.Check
	if d.Pool != nil {
		readyCheck = d.Pool.Ping
	}
	app.Get("/readyz", health.Ready(readyCheck))
	// After the two probes: a host must not restart the server during a restore.
	app.Use(stopReads(d.Backups))
	registerOAuthRoutes(app, d)
	app.All("/mcp", adaptor.HTTPHandler(mcpserver.NewHandler(mcpserver.Deps{
		Auth:         d.Auth,
		Audit:        d.Audit,
		Store:        d.Store,
		Redirects:    d.Redirects,
		Media:        d.Media,
		Menus:        d.Menus,
		Terms:        d.Terms,
		MaxBodyBytes: MaxRequestBody,
		Writes:       d.entrySaves,
	})))

	app.Get("/api/v1/openapi.json", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
		return c.Send(openapi.Admin)
	})
	registerPublicAPIRoutes(app, d)
	registerCommentFormRoutes(app, d)

	// Before every admin route: those of two-step sign-in and passkeys are not in the group.
	app.Use("/api/v1/admin", auditWrites(d.Audit))
	registerLoginRoutes(app, d)
	registerInviteAcceptRoutes(app, d)
	registerEmailChangeConfirmRoute(app, d)
	registerMailReportRoute(app, d)
	if d.TwoFactorEnabled {
		registerTwoFactorRoutes(app, d)
	}
	registerPasskeyRoutes(app, d)
	registerOIDCRoutes(app, d)
	secureCookie := strings.HasPrefix(d.SiteURL, "https://")
	registerEventStreamRoute(app, d, secureCookie)
	registerPublishStatusRoute(app, d, secureCookie)
	registerSessionExpiryRoute(app, d, secureCookie)
	adm := app.Group("/api/v1/admin", auth.MiddlewareWithConfig(d.Auth, auth.MiddlewareConfig{SecureCookie: secureCookie, OnUser: creditDeployActor}),
		requireTypist, refuseDuringImpersonation)
	registerSessionRoutes(adm, d)
	registerSecondStepProofRoute(adm, d)
	registerAuditRoutes(adm, d)
	registerImpersonationRoutes(adm, d)
	registerOIDCPolicyRoutes(adm, d)
	registerOIDCIdentityRoutes(adm, d)
	registerProfileRoutes(adm, d)
	registerPreferenceRoutes(adm, d)
	registerSectionStyleRoutes(adm, d)
	registerContentModelRoutes(adm, d)
	registerEntryViewRoutes(adm, d)
	registerNotificationRoutes(adm, d)
	registerRedirectRoutes(adm, d)
	registerRevisionRoutes(adm, d)
	registerDraftRoutes(adm, d)
	registerPreviewRoutes(adm, d)
	registerLivePreviewRoutes(adm, d)
	registerMediaRoutes(adm, d)
	registerMenuRoutes(adm, d)
	registerGlobalRoutes(adm, d)
	registerTermRoutes(adm, d)
	registerSettingsRoutes(adm, d)
	registerCommentRoutes(adm, d)
	registerThemeRoutes(adm, d)
	registerAgentRoutes(adm, d)
	registerSignedBotRoutes(adm, d)
	registerAgentReadinessRoutes(adm, d)
	registerCacheRoutes(adm, d)
	registerLanguageRoutes(adm, d)
	registerTranslationRoutes(adm, d)
	registerIntegrationRoutes(adm, d)
	registerPublishingHostRoutes(adm, d)
	registerMonitoringRoutes(adm, d)
	registerNetworkAccessRoutes(adm, d)
	registerEmailRoutes(adm, d)
	registerAnalyticsReportRoutes(adm, d)
	registerSeoCheckRoutes(adm, d)
	registerBackupRoutes(adm, d)
	registerExportRoutes(adm, d)
	registerSiteZipRoutes(adm, d)
	registerImportRoutes(adm, d)
	registerWebhookRoutes(adm, d)
	registerHomeRoutes(adm, d)
	registerEntryRoutes(adm, d)
	registerReleaseRoutes(adm, d)
	registerReviewRoutes(adm, d)
	registerReviewThreadRoutes(adm, d)
	registerDeployRoutes(adm, d)
	registerDeployHookRoutes(adm, d)
	registerUserRoutes(adm, d)
	registerRoleRoutes(adm, d)
	registerInviteRoutes(adm, d)
	registerTokenRoutes(adm, d)
	registerShellRoutes(adm, d)
	registerSiteRoutes(adm, d)
	registerHealthRoutes(adm, d)
	registerSetupRoutes(adm, d)

	return app
}

// creditDeployActor puts the signed-in user in the request context, so a store
// that queues a deploy can name who made the change. While an administrator
// views as u, it also carries that administrator, for writes that record
// their actor.
func creditDeployActor(c fiber.Ctx, u *auth.User) {
	ctx := deploy.WithActor(c.Context(), u.ID)
	if sess, ok := auth.SessionFromContext(c); ok && sess.Impersonation != nil {
		ctx = deploy.WithImpersonator(ctx, sess.Impersonation.AdministratorID)
	}
	c.SetContext(ctx)
}
