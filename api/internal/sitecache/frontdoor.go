package sitecache

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"

	"gocms/api/internal/auth"
	"gocms/api/internal/botauth"
	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/health"
	"gocms/api/internal/logging"
	"gocms/api/internal/mcpserver"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

// readTimeout covers headers and body, so a client that trickles a request cannot
// hold a connection and its buffer indefinitely. A variable so that tests can
// shorten it.
var readTimeout = 15 * time.Second

// The other listener limits.
const (
	writeTimeout = 2 * time.Minute
	idleTimeout  = 60 * time.Second
	bodyLimit    = 1 << 20
)
const imageCacheControl = "public, max-age=31536000"

// unlistedImageCacheControl is imageCacheControl for a CDN that purges by URL.
// The image endpoint accepts any version, and a purge lists only those a file
// had, so a copy the CDN stored under another one has to expire there.
const unlistedImageCacheControl = imageCacheControl + ", s-maxage=3600, stale-if-error=86400"

// revalidateCacheControl lets a browser or CDN keep a copy that it may serve
// only after asking whether it is still current.
const revalidateCacheControl = "public, max-age=0, must-revalidate"

const noindexRobotsTxt = "User-agent: *\nDisallow: /\n"

// mediaCacheControl makes browsers and CDNs revalidate an original, because a
// replace overwrites the bytes at its key; the ETag keeps that a 304.
const mediaCacheControl = revalidateCacheControl

// imageCacheTTL matches the browser's year. A replace overwrites the bytes at
// a media storage key, and its media:<id> purge drops the cached copies.
const imageCacheTTL = 365 * 24 * time.Hour

// stale-if-error lets a CDN in front keep serving its copy while the front
// door answers with errors or not at all; without it the CDN goes down with Sill.
const (
	pageStaleIfError  = 24 * time.Hour
	entryStaleIfError = 7 * 24 * time.Hour
)

func isEntryTag(tag string) bool { return strings.HasPrefix(tag, "entry:") }

// RedirectLookup is implemented by redirects.Store.
type RedirectLookup interface {
	GetBySourcePath(ctx context.Context, path string) (redirects.Redirect, error)
}

// RedirectHitRecorder is implemented by redirects.HitCounter. RecordHit must
// not block, because it runs while the visitor waits.
type RedirectHitRecorder interface {
	RecordHit(id uuid.UUID)
}

// BotRecorder is implemented by botauth.SeenStore. Record must not block,
// because it runs while the visitor waits.
type BotRecorder interface {
	Record(bot botauth.Bot, treatment string)
}

// NotFoundRecorder is implemented by redirects.Store.
type NotFoundRecorder interface {
	RecordNotFound(ctx context.Context, hit redirects.NotFoundHit) (redirects.NotFound, error)
}

type Config struct {
	NetworkAccess         *netaccess.Follower
	NetworkAccessCounter  *netaccess.Counter
	NetworkAccessSubjects *subjects.Lookup
	NetworkAccessOff      bool
	// NetworkGateway checks signed Cloudflare Access or Google IAP passes.
	NetworkGateway GatewayVerifier
	Origin         string
	APIOrigin      string
	SiteURL        string
	MCPPublicURL   string
	Cache          Store
	Redirects      RedirectLookup
	RedirectHits   RedirectHitRecorder

	PublicInteractiveOrigin string
	// BotSeen, when set, is told about each request whose Web Bot Auth
	// signature verified.
	BotSeen    BotRecorder
	NotFound   NotFoundRecorder
	HTTPClient *http.Client
	// OAuthAPITransport, when set, carries OAuth API requests inside this process.
	OAuthAPITransport http.RoundTripper
	// SiteKey, when set, goes in SiteKeyHeader on the two requests the door
	// sends without the visitor's credentials after its own per-visitor search
	// limit allowed them, and on the anonymous comment form requests whose own
	// limits passed. The API need not count those searches again. No other request carries it.
	SiteKey string
	// NetworkKey goes in NetworkCheckedHeader on OAuth requests to the API in
	// this process, and nowhere else.
	NetworkKey string
	Timeout    time.Duration
	// PageTTL is PAGE_CACHE_TTL, or zero when the server does not set it.
	PageTTL        time.Duration
	Now            func() time.Time
	Media          storage.Driver
	StaticDir      string
	Noindex        bool
	PublicAPIRate  int
	PublicAPIOff   bool
	TrustedProxies []string
	LogRequests    logging.RequestLog
	ReadyCheck     health.Check
	BotAuthKey     *botauth.Key
	BotVerifier    *botauth.Verifier
	MeterProvider  metric.MeterProvider
	// MeterProviderFollow registers the front door for later exporter swaps.
	MeterProviderFollow func(func(metric.MeterProvider) error) error
	// Hits, when set, counts how the cache answered each request.
	Hits *HitCounter
	// SiteBehavior is read on every page request, so it must not query the
	// database.
	SiteBehavior func(context.Context) (SiteBehavior, error)
	// CDNTagHeader, when set, repeats a cached page's tags in this response
	// header so a CDN in front can purge them by tag.
	CDNTagHeader string
	// CDNPurgesByURL says that the CDN in front is purged by address, so it must
	// not keep a copy at an address the purge cannot list.
	CDNPurgesByURL bool
	// DevRenderer says that Origin may be Astro's development server, whose
	// module addresses need their query.
	DevRenderer bool
	// PurgeGate is the purge listener's in-memory barrier for a shared cache.
	// It must be the gate belonging to Cache; nil leaves the memory driver path unchanged.
	PurgeGate *PurgeGate
}

// SiteIcon is the chosen site icon as the front door links and serves it.
type SiteIcon struct {
	URL     string
	Version string
}

// SiteBehavior is the part of the site settings the front door applies itself.
type SiteBehavior struct {
	MaintenanceMode bool
	// SiteIcon is the chosen icon's media path and file version; empty while none is set.
	SiteIcon SiteIcon
	// RobotsTxt replaces the renderer's /robots.txt when not empty.
	RobotsTxt string
	// Static serves the build in StaticDir instead of the renderer. Without
	// SiteBehavior, a configured StaticDir is always served.
	Static bool
	// SearchForAgents serves the public search at /.well-known/search.
	SearchForAgents bool
	// CacheLifetimes are the saved lifetimes; a kind without one has its default.
	CacheLifetimes cachelifetime.Seconds
	// LanguageRoots are the home addresses of the active languages.
	LanguageRoots []string
	// CDNPurgeOff says that an administrator turned CDN purging off.
	CDNPurgeOff bool
}

type frontDoor struct {
	networkAccess         *netaccess.Follower
	networkAccessCounter  *netaccess.Counter
	networkAccessSubjects *subjects.Lookup
	networkAccessOff      bool
	networkGateway        GatewayVerifier
	origin                *url.URL
	apiOrigin             *url.URL
	cache                 Store
	redirects             RedirectLookup
	redirectHits          RedirectHitRecorder
	notFound              NotFoundRecorder
	client                *http.Client
	oauthClient           *http.Client
	oauthInProcess        bool
	siteKey               string
	networkKey            string
	timeout               time.Duration
	pageTTL               time.Duration
	rendererBuild         atomic.Pointer[seenBuild]
	rendersAsked          atomic.Uint64
	cdnTagHeader          string
	cdnTagSep             string
	cdnPurgesByURL        bool
	now                   func() time.Time
	media                 storage.Driver
	imagePublicBase       string
	imageRenders          chan struct{}
	static                *staticFiles
	group                 renderGroup
	publicAPIRate         int
	publicAPIOff          bool
	publicAPILimiter      *publicAPIRateLimiter
	searchLimiter         *publicAPIRateLimiter
	imageLimiter          *publicAPIRateLimiter
	beaconLimiter         *publicAPIRateLimiter
	commentLimiter        *auth.RateLimiter
	commentEntryLimiter   *auth.RateLimiter
	commentSentLimiter    *auth.RateLimiter
	trustedProxies        []*net.IPNet
	siteURL               string
	botAuthKey            *botauth.Key
	botVerifier           *botauth.Verifier
	botSeen               BotRecorder
	metrics               *frontDoorMetrics
	noindex               bool
	devRenderer           bool
	siteBehavior          func(context.Context) (SiteBehavior, error)

	publicInteractiveOrigin string
}

// NewApp builds the public Fiber front door. It deliberately has no admin or
// build API routes; those stay on the API listener.
func NewApp(cfg Config) (*fiber.App, error) {
	originText := cfg.Origin
	if originText == "" {
		originText = "http://localhost:4321"
	}
	origin, err := url.Parse(originText)
	if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
		return nil, errors.New("RENDER_ORIGIN_URL must be an absolute http(s) URL")
	}
	apiOriginText := cfg.APIOrigin
	if apiOriginText == "" {
		apiOriginText = "http://localhost:8795"
	}
	apiOrigin, err := url.Parse(apiOriginText)
	if err != nil || apiOrigin.Host == "" || (apiOrigin.Scheme != "http" && apiOrigin.Scheme != "https") {
		return nil, errors.New("CMS_API_URL must be an absolute http(s) URL")
	}
	if cfg.MCPPublicURL != "" {
		mcpURL, err := url.Parse(cfg.MCPPublicURL)
		if err != nil || mcpURL.Host == "" || (mcpURL.Scheme != "http" && mcpURL.Scheme != "https") {
			return nil, errors.New("MCP_PUBLIC_URL must be an absolute http(s) URL")
		}
	}
	trustedProxies, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES must contain CIDRs: %w", err)
	}
	publicAPIRate := cfg.PublicAPIRate
	if publicAPIRate == 0 && !cfg.PublicAPIOff {
		publicAPIRate = 120
	}
	if publicAPIRate < 0 {
		return nil, errors.New("PUBLIC_API_RATE must be non-negative")
	}
	cache := cfg.Cache
	if cache == nil {
		cache = &OffStore{}
	}
	if cfg.PurgeGate != nil {
		cache = &generationGuardStore{Store: cache, gate: cfg.PurgeGate}
	}
	client := &http.Client{}
	if cfg.HTTPClient != nil {
		copied := *cfg.HTTPClient
		client = &copied
	}
	// The renderer's redirects (such as Astro adding a trailing slash) go to the
	// visitor; following them here would serve one page at two URLs.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	oauthClient := client
	if cfg.OAuthAPITransport != nil {
		copied := *client
		copied.Transport = cfg.OAuthAPITransport
		oauthClient = &copied
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	var static *staticFiles
	if cfg.StaticDir != "" {
		static, err = newStaticFiles(cfg.StaticDir)
		if err != nil {
			return nil, err
		}
	}
	botVerifier := cfg.BotVerifier
	if botVerifier == nil {
		botVerifier = botauth.NewVerifier(nil)
	}
	var notFound NotFoundRecorder
	if cfg.NotFound != nil {
		notFound = newNotFoundBudget(cfg.NotFound, now)
	}
	metrics, err := newFrontDoorMetrics(cfg.MeterProvider, cfg.Hits, cfg.MeterProviderFollow)
	if err != nil {
		return nil, err
	}
	networkAccessSubjects := cfg.NetworkAccessSubjects
	if networkAccessSubjects == nil {
		networkAccessSubjects = subjects.New(nil, nil)
	}
	door := &frontDoor{
		origin: origin, apiOrigin: apiOrigin, cache: cache, redirects: cfg.Redirects, redirectHits: cfg.RedirectHits, notFound: notFound,
		client: client, oauthClient: oauthClient, oauthInProcess: cfg.OAuthAPITransport != nil, siteKey: cfg.SiteKey, networkKey: cfg.NetworkKey,
		networkAccess: cfg.NetworkAccess, networkAccessCounter: cfg.NetworkAccessCounter, networkAccessSubjects: networkAccessSubjects, networkAccessOff: cfg.NetworkAccessOff, networkGateway: cfg.NetworkGateway,
		timeout: timeout, pageTTL: cfg.PageTTL,
		cdnTagHeader: cfg.CDNTagHeader, cdnTagSep: cdnTagSeparator(cfg.CDNTagHeader), cdnPurgesByURL: cfg.CDNPurgesByURL,
		now: now, media: cfg.Media, imagePublicBase: publicMediaBase(cfg.Media),
		imageRenders: make(chan struct{}, imageRenderConcurrency), static: static,
		publicAPIRate: publicAPIRate, publicAPIOff: cfg.PublicAPIOff,
		publicAPILimiter: newPublicAPIRateLimiter(publicAPIRate, now), trustedProxies: trustedProxies,
		searchLimiter:  newPublicAPIRateLimiter(publicAPISearchRate, now),
		imageLimiter:   newPublicAPIRateLimiter(imageRenderRate, now),
		beaconLimiter:  newPublicAPIRateLimiter(notFoundBeaconRate, now),
		commentLimiter: newCommentLimiter(commentFormAddressRate, now), commentEntryLimiter: newCommentLimiter(commentFormEntryRate, now),
		commentSentLimiter: newCommentLimiter(commentSentRate, now),
		siteURL:            cfg.SiteURL,
		botAuthKey:         cfg.BotAuthKey, botVerifier: botVerifier, botSeen: cfg.BotSeen,
		metrics: metrics, noindex: cfg.Noindex, devRenderer: cfg.DevRenderer, siteBehavior: cfg.SiteBehavior,

		publicInteractiveOrigin: cfg.PublicInteractiveOrigin,
	}
	app := fiber.New(fiber.Config{
		Immutable:    true,
		ErrorHandler: errorHandler,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		IdleTimeout:  idleTimeout,
		BodyLimit:    bodyLimit,
	})
	server := app.Server()
	server.Handler = privateBoundary(server.Handler, cfg.CDNTagHeader)
	server.ErrorHandler = privateErrorBoundary(server.ErrorHandler, cfg.CDNTagHeader)
	app.Use(recoverMiddleware())
	app.Use(door.usePagePath)
	app.Use(markPreview)
	if cfg.LogRequests != logging.RequestLogNone {
		app.Use(logging.RequestLogger(cfg.LogRequests))
	}
	if metrics != nil {
		app.Use(metrics.middleware())
	}
	app.Use(refuseEscapedTwice)
	if cfg.Noindex {
		// The renderer reads its own SITE_NOINDEX, which can be unset, and
		// cached and static pages do not reach it.
		app.Use(func(c fiber.Ctx) error {
			err := c.Next()
			c.Set("X-Robots-Tag", "noindex, nofollow")
			return err
		})
	}
	app.Use(func(c fiber.Ctx) error {
		bot := door.verifyBot(c)
		err := c.Next()
		if bot.KeyID != "" && door.botSeen != nil {
			door.botSeen.Record(bot, botTreatment(c, err))
		}
		return err
	})
	if !door.publicAPIOff {
		app.Use(func(c fiber.Ctx) error {
			err := c.Next()
			if c.Path() == "/" && (c.Method() == http.MethodGet || c.Method() == http.MethodHead) && door.apiDiscoveryEnabled(c) {
				addAPICatalogLink(c)
			}
			return err
		})
		app.All(apiCatalogPath, door.serveAPICatalog)
		app.All(openAPIDiscoveryPath, door.serveOpenAPI)
		app.All(agentSearchPath, door.serveAgentSearch)
	}
	ard := door.byAPIDiscovery(func(on bool) http.Handler {
		return mcpserver.NewARDHandler(cfg.MCPPublicURL, cfg.SiteURL, on)
	})
	app.Get("/.well-known/ard.json", ard)
	app.Head("/.well-known/ard.json", ard)
	if cfg.MCPPublicURL != "" {
		mcpDiscovery := adaptor.HTTPHandler(mcpserver.NewDiscoveryHandler(cfg.MCPPublicURL))
		for _, path := range []string{"/.well-known/mcp", "/.well-known/mcp/server-card.json"} {
			app.Get(path, mcpDiscovery)
			app.Head(path, mcpDiscovery)
		}
	}
	agentCatalog := door.byAPIDiscovery(func(on bool) http.Handler {
		return mcpserver.NewAgentCatalogHandler(cfg.MCPPublicURL, cfg.SiteURL, on)
	})
	for _, path := range []string{"/.well-known/agent.json", "/.well-known/agent-skills/index.json", "/.well-known/agent-skills/gocms-content/SKILL.md"} {
		app.Get(path, agentCatalog)
		app.Head(path, agentCatalog)
	}
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/oauth/authorize", "/oauth/token"} {
		app.All(path, door.handleOAuthAPI)
	}
	app.Post(notFoundBeaconPath, door.handleNotFoundBeacon)
	app.All("/_comments/*", door.handleComments)
	app.All(publicAPIPrefix, door.handlePublicAPI)
	app.All(publicAPIPrefix+"/*", door.handlePublicAPI)
	if cfg.Media != nil {
		app.Get("/media/*", door.serveMedia)
		app.Head("/media/*", door.serveMedia)
	}
	app.Get("/favicon.ico", door.serveFavicon)
	app.Head("/favicon.ico", door.serveFavicon)
	app.Get("/readyz", health.Ready(cfg.ReadyCheck))
	app.Get("/preview/:token", door.servePreview)
	app.Head("/preview/:token", door.servePreview)
	app.Get("/preview/:token/section/:key", door.servePreview)
	app.Head("/preview/:token/section/:key", door.servePreview)
	app.Get("/preview/:token/sample/:type/:style", door.servePreview)
	app.Head("/preview/:token/sample/:type/:style", door.servePreview)
	app.Get("/preview/:token/site/*", door.servePreview)
	app.Head("/preview/:token/site/*", door.servePreview)
	app.Use(func(c fiber.Ctx) error {
		// Fiber replays Use handlers for a request the server refused while
		// reading it, with the error status already set; that request must not
		// reach the renderer.
		if c.Response().StatusCode() >= fiber.StatusBadRequest {
			return nil
		}
		return door.handle(c)
	})
	return app, nil
}

// botTreatment says how the door answered a verified bot's request.
func botTreatment(c fiber.Ctx, err error) string {
	status := c.Response().StatusCode()
	if err != nil {
		var fe *fiber.Error
		if !errors.As(err, &fe) {
			return botauth.TreatmentError
		}
		status = fe.Code
	}
	switch status {
	case fiber.StatusTooManyRequests:
		return botauth.TreatmentRateLimited
	case fiber.StatusUnauthorized, fiber.StatusForbidden:
		return botauth.TreatmentRefused
	}
	return botauth.TreatmentServed
}

// verifyBot returns the bot whose signature verified, or the zero Bot.
func (d *frontDoor) verifyBot(c fiber.Ctx) botauth.Bot {
	if c.Get("Signature") == "" || c.Get("Signature-Input") == "" || c.Get("Signature-Agent") == "" {
		return botauth.Bot{}
	}
	req, err := http.NewRequestWithContext(requestContext(c), c.Method(), c.Scheme()+"://"+c.Host()+c.OriginalURL(), nil)
	if err != nil {
		return botauth.Bot{}
	}
	copyRequestHeaders(req, c)
	// The verifier reads this only to budget directory fetches per client.
	req.RemoteAddr = ClientKey(c, d.trustedProxies)
	bot, err := d.botVerifier.Verify(requestContext(c), req)
	if err != nil {
		return botauth.Bot{}
	}
	return bot
}

func (d *frontDoor) serveBotDirectory(c fiber.Ctx, head bool) error {
	if d.botAuthKey == nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	body, err := d.botAuthKey.DirectoryJSON()
	if err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}
	c.Set(fiber.HeaderContentType, botauth.DirectoryContentType)
	c.Set(fiber.HeaderCacheControl, "public, max-age=86400")
	if head {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.Send(body)
}

func (d *frontDoor) serveRobots(c fiber.Ctx, body string, head bool) error {
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	d.setCacheControl(c, cachelifetime.Robots, pageStaleIfError)
	// Saving the site settings publishes the site tag.
	d.setCDNTags(c, []string{"site"})
	if head {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.SendString(body)
}

// serveMaintenance answers 503 with Retry-After so crawlers keep the pages
// indexed, and no-store so no cache in front keeps the notice after it ends.
func serveMaintenance(c fiber.Ctx, head bool) error {
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderRetryAfter, "3600")
	c.Status(fiber.StatusServiceUnavailable)
	if head {
		return c.Send(nil)
	}
	return c.SendString("This site is down for maintenance. Please try again later.\n")
}

// serveFavicon answers the browser's fixed icon address from the settings
// snapshot. A redirect an editor added for the address still wins.
func (d *frontDoor) serveFavicon(c fiber.Ctx) error {
	rule, hasRule := d.findRedirect(c, c.Path(), c.Path())
	if hasRule && !rule.OnlyWhenMissing {
		return d.serveRedirect(c, rule)
	}
	b, ok := d.behavior(c)
	key, isMedia := strings.CutPrefix(b.SiteIcon.URL, "/media/")
	if !ok || !isMedia || key == "" || d.media == nil {
		if !ok && d.servesStatic(c) {
			return d.handle(c)
		}
		if hasRule {
			return d.serveFallbackRedirect(c, rule, c.Path())
		}
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusNotFound).SendString("Not found\n")
	}
	// A permanent media redirect would keep sending browsers to the key of an
	// icon the administrator has since replaced.
	return d.serveMediaKey(c, key, false, "site")
}

func (d *frontDoor) serveMedia(c fiber.Ctx) error {
	return d.serveMediaKey(c, c.Params("*"), true)
}

func (d *frontDoor) serveMediaKey(c fiber.Ctx, key string, publicRedirect bool, extraTags ...string) error {
	logging.SetCacheStatus(c, "bypass")
	// Browser uploads land under pending/ before they are checked.
	if storage.HasPendingSegment(key) {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if tag := mediaTag("/media/" + key); tag != "" {
		extraTags = append(extraTags, tag)
	}
	d.setCDNTags(c, extraTags)
	if publicRedirect {
		if public, ok := d.media.(mediaPublicURLer); ok {
			if target := public.PublicURL(key); target != "" {
				c.Set(fiber.HeaderLocation, target)
				return c.SendStatus(fiber.StatusMovedPermanently)
			}
		}
	}
	r, err := d.media.Open(requestContext(c), key)
	if err != nil {
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusNotFound).SendString("Not found\n")
	}
	buffered := bufio.NewReader(r)
	head, err := buffered.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		_ = r.Close()
		return badGateway(c)
	}
	mimeType := storage.Sniff(head)
	c.Set(fiber.HeaderContentType, mimeType)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set(fiber.HeaderCacheControl, mediaCacheControl)
	if mimeType == "application/pdf" {
		c.Set(fiber.HeaderContentDisposition, "attachment")
	}
	var size int64 = -1
	var etag string
	var lastModified time.Time
	if meta, ok := r.(storage.ObjectReader); ok {
		size = meta.Size()
		etag = meta.ETag()
		lastModified = meta.LastModified()
		if etag != "" {
			c.Set(fiber.HeaderETag, etag)
		}
		if !lastModified.IsZero() {
			c.Set(fiber.HeaderLastModified, lastModified.UTC().Format(http.TimeFormat))
		}
		if mediaNotModified(c, etag, lastModified) {
			_ = r.Close()
			c.Response().Header.Del(fiber.HeaderContentLength)
			return c.SendStatus(fiber.StatusNotModified)
		}
	}
	if c.Method() == http.MethodHead {
		if size >= 0 {
			c.Set(fiber.HeaderContentLength, fmt.Sprintf("%d", size))
		}
		_ = r.Close()
		return c.Status(fiber.StatusOK).Send(nil)
	}
	stream := &mediaStream{reader: buffered, closer: r}
	if size >= 0 && int64(int(size)) == size {
		return c.SendStream(stream, int(size))
	}
	return c.SendStream(stream)
}

type mediaPublicURLer interface {
	PublicURL(key string) string
}

// publicMediaBase is the URL every public media object URL starts with, or ""
// when media has no public origin.
func publicMediaBase(driver storage.Driver) string {
	public, ok := driver.(mediaPublicURLer)
	if !ok {
		return ""
	}
	const probe = "probe"
	return strings.TrimSuffix(public.PublicURL(probe), probe)
}

type mediaStream struct {
	reader *bufio.Reader
	closer io.Closer
}

func (s *mediaStream) Read(p []byte) (int, error) { return s.reader.Read(p) }
func (s *mediaStream) Close() error               { return s.closer.Close() }

func mediaNotModified(c fiber.Ctx, etag string, lastModified time.Time) bool {
	if noneMatch := c.Get(fiber.HeaderIfNoneMatch); noneMatch != "" {
		return etag != "" && matchesETag(noneMatch, etag)
	}
	if lastModified.IsZero() {
		return false
	}
	since, err := http.ParseTime(c.Get(fiber.HeaderIfModifiedSince))
	return err == nil && !lastModified.Truncate(time.Second).After(since)
}

// staticMode reports whether the site is in static mode, built or not. The
// public API, API discovery and previews are off in static mode.
func (d *frontDoor) staticMode(c fiber.Ctx) bool {
	if d.static == nil {
		return false
	}
	if d.siteBehavior == nil {
		return true
	}
	b, err := d.siteBehavior(requestContext(c))
	return err != nil || b.Static
}

// servesStatic reports whether the static build answers a page request rather
// than the renderer. Until the first build exists the renderer keeps serving
// pages, so switching a running site to static does not take it down.
func (d *frontDoor) servesStatic(c fiber.Ctx) bool {
	return d.staticMode(c) && d.static.built()
}

// staticOff answers a request for a feature that is off in static mode, as
// the static build would; before the first build it is a plain 404, so the
// request never reaches the renderer.
func (d *frontDoor) staticOff(c fiber.Ctx) error {
	if d.static.built() {
		return d.handle(c)
	}
	return c.SendStatus(fiber.StatusNotFound)
}

// pagePath returns the path the door answers a request for path at, and false
// when no page can have it. A static build answers the path as it was sent.
func (d *frontDoor) pagePath(c fiber.Ctx, path string) (string, bool) {
	page := redirects.PagePath(path)
	if redirects.EscapedTwice(page) {
		return "", false
	}
	if page == path || d.servesStatic(c) {
		return path, true
	}
	return page, true
}

// sentPath is a request's path before usePagePath changes it: raw as the
// request line has it, routed as Fiber reads it.
type sentPath struct{ raw, routed string }

// escapedTwicePath stands for any path that is escaped twice, so the request log
// has a record of the request but nothing the path holds, such as a preview token.
const escapedTwicePath = "/[escaped twice]/"

type escapedTwice struct{}

// usePagePath gives every spelling of a page's address the page's own path. It
// runs before the routes and markPreview, so a spelling cannot reach the
// renderer past the handler that owns its path, such as the preview handler. It
// leaves a path that is escaped twice to refuseEscapedTwice.
func (d *frontDoor) usePagePath(c fiber.Ctx) error {
	routed := c.Path()
	page, ok := d.pagePath(c, routed)
	if !ok {
		c.Locals(escapedTwice{}, true)
		c.Path(escapedTwicePath)
		return c.Next()
	}
	if page != routed {
		c.Locals(sentPath{}, sentPath{raw: string(c.Request().URI().PathOriginal()), routed: routed})
		c.Path(page)
	}
	return c.Next()
}

// refuseEscapedTwice answers a path that is escaped twice with 404. It runs right
// after the request log and the metrics, before anything reads the request.
func refuseEscapedTwice(c fiber.Ctx) error {
	if c.Locals(escapedTwice{}) == nil {
		return c.Next()
	}
	logging.SetCacheStatus(c, "bypass")
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	return c.Status(fiber.StatusNotFound).SendString("Not found\n")
}

func pathAsSent(c fiber.Ctx) sentPath {
	if sent, ok := c.Locals(sentPath{}).(sentPath); ok {
		return sent
	}
	return sentPath{raw: string(c.Request().URI().PathOriginal()), routed: c.Path()}
}

func (d *frontDoor) handle(c fiber.Ctx) error {
	logging.SetCacheStatus(c, "bypass")
	method := c.Method()
	if (method == http.MethodGet || method == http.MethodHead) && c.Path() == botauth.DirectoryPath {
		return d.serveBotDirectory(c, method == http.MethodHead)
	}
	isRobots := c.Path() == "/robots.txt"
	if isRobots && d.noindex && (method == http.MethodGet || method == http.MethodHead) {
		return d.serveRobots(c, noindexRobotsTxt, method == http.MethodHead)
	}
	if d.siteBehavior != nil {
		// A failed read serves the site as usual rather than taking it down.
		if b, err := d.siteBehavior(requestContext(c)); err == nil {
			if isRobots && b.RobotsTxt != "" && (method == http.MethodGet || method == http.MethodHead) {
				return d.serveRobots(c, b.RobotsTxt, method == http.MethodHead)
			}
			if b.MaintenanceMode && !isRobots {
				return serveMaintenance(c, method == http.MethodHead)
			}
		}
	}
	path, sent := c.Path(), pathAsSent(c)
	readsPage := method == http.MethodGet || method == http.MethodHead
	// One build answers the whole request: a switch to live can retire it at
	// any moment.
	build := ""
	if d.staticMode(c) {
		build, _ = d.static.currentRoot()
	}
	static := build != ""
	if !static {
		if otherImagePath(sent.raw, sent.routed) {
			c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
			return c.Status(fiber.StatusNotFound).SendString("Not found\n")
		}
		// With trailingSlash "always", Astro serves resized images at /_image/.
		if path == "/_image/" && readsPage {
			return d.handleImage(c, method)
		}
	}
	rule, found := d.findRedirect(c, sent.routed, path)
	if found && !rule.OnlyWhenMissing {
		return d.serveRedirect(c, rule)
	}
	if !readsPage {
		c.Set(fiber.HeaderAllow, "GET, HEAD")
		return c.SendStatus(fiber.StatusMethodNotAllowed)
	}
	devModule := d.devRenderer && isDevModulePath(path)
	// An imported rule for such a path still waits for the site's 404 there.
	if !found && !devModule {
		if clean := redirects.CleanPath(path); clean != path {
			return serveCleanPath(c, clean)
		}
	}
	if static {
		// Static files have no content tags; their address tags let an address
		// purge reach them, while every content publish still purges site.
		d.setCDNTags(c, append([]string{"site"}, addressTags(path, path)...))
		var missing func() error
		if found {
			// A new build can put a file at path, and every build purges site.
			missing = func() error { return d.serveFallbackRedirect(c, rule, path, "site") }
		}
		if missing == nil && d.publicInteractiveOrigin != "" && commentAssetPath(path) {
			missing = func() error { return d.serveCommentAsset(c, method) }
		}
		return d.static.serve(c, build, path, method == http.MethodHead, d.notFound, missing)
	}

	upstreamPath, cacheKey := markdownPaths(path, c.Get(fiber.HeaderAccept))
	visitorQuery := string(c.Request().URI().QueryString())
	if isSearchPagePath(path) && visitorQuery != "" {
		// The renderer gets the normalised query too, so the page always matches
		// the key it is cached under; without a q it is the plain search form.
		query := normalSearchPageQuery(c)
		c.Request().URI().SetQueryString(query)
		if query != "" {
			return d.handleSearchPage(c, method)
		}
	}
	if !devModule {
		// The cache key has no query, so a page that depended on one would be
		// stored for everyone.
		c.Request().URI().SetQueryString("")
	}

	// HEAD has the same representation headers as GET. Render it as GET so a
	// HEAD miss can fill the page cache, then suppress the body below.
	upstreamMethod := method
	if method == http.MethodHead {
		upstreamMethod = http.MethodGet
	}
	// A negotiated request shares renders only with other negotiated requests for
	// the same page, never with a direct request for the mirror URL.
	groupKey := http.MethodGet + " " + cacheKey
	if upstreamPath != path {
		groupKey = http.MethodGet + " " + path + " as markdown"
	}

	// Only a dev server module still has its query here. It is never cached;
	// concurrent identical requests render once.
	if query := c.Request().URI().QueryString(); len(query) > 0 {
		resp, err := d.group.Do(groupKey+"?"+string(query), func() (*originResponse, error) {
			return d.fetchNegotiated(c, upstreamMethod, path, upstreamPath)
		})
		if err != nil || resp == nil {
			return badGateway(c)
		}
		if resp.status == http.StatusNotFound && found {
			return d.serveFallbackRedirect(c, rule, path)
		}
		d.setCDNTags(c, parseTags(resp.header.Get("X-Cache-Tags")))
		return writeOriginResponse(c, resp, method == http.MethodHead)
	}

	if entry, ok, err := d.cache.Get(requestContext(c), cacheKey); err == nil && ok && d.fresh(entry) {
		logging.SetCacheStatus(c, "hit")
		return d.writeEntry(c, entry, method == http.MethodHead)
	}
	// Only entries have a markdown mirror; any other page is served as HTML.
	if entry, ok := d.htmlWithoutMirror(c, path, upstreamPath); ok && d.fresh(entry) {
		logging.SetCacheStatus(c, "hit")
		return d.writeEntry(c, entry, method == http.MethodHead)
	}
	logging.SetCacheStatus(c, "miss")

	resp, err := d.group.Do(groupKey, func() (*originResponse, error) {
		return d.fetchNegotiated(c, upstreamMethod, path, upstreamPath)
	})
	if resp != nil && resp.path != "" && resp.path != upstreamPath {
		// The page has no mirror and HTML was served: it belongs under the HTML path.
		cacheKey = resp.path
	}

	if err != nil || (resp != nil && resp.status >= 500) {
		// A purged copy may be content that was withdrawn; it is never revived.
		if entry, ok, lookupErr := d.cache.Get(requestContext(c), cacheKey); lookupErr == nil && ok && !entry.Purged {
			logging.SetCacheStatus(c, "stale")
			return d.writeEntry(c, entry, method == http.MethodHead)
		}
		if entry, ok := d.htmlWithoutMirror(c, path, upstreamPath); ok && !entry.Purged {
			logging.SetCacheStatus(c, "stale")
			return d.writeEntry(c, entry, method == http.MethodHead)
		}
		if err != nil {
			return badGateway(c)
		}
	}
	if resp == nil {
		return badGateway(c)
	}

	if resp.status == http.StatusNotFound || resp.status == http.StatusGone {
		_ = d.cache.Delete(requestContext(c), cacheKey)
	}
	if resp.status == http.StatusNotFound && found {
		logging.SetCacheStatus(c, "bypass")
		return d.serveFallbackRedirect(c, rule, path)
	}
	if resp.status == http.StatusNotFound && d.notFound != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = d.notFound.RecordNotFound(ctx, notFoundHit(c, path))
		cancel()
	}

	if resp.status == http.StatusOK && isCacheableRepresentation(resp.header) && shareable(resp.header) {
		entry := d.entryFromResponse(resp)
		entry.Tags = append(entry.Tags, addressTags(path, cacheKey)...)
		entry = d.store(c, cacheKey, entry)
		return d.writeEntry(c, entry, method == http.MethodHead)
	}
	// A tagged permanent redirect (a configured home's own address) is cached and
	// purged like a page; untagged ones such as the trailing-slash redirect are not.
	if resp.status == http.StatusMovedPermanently && len(parseTags(resp.header.Get("X-Cache-Tags"))) > 0 && shareable(resp.header) {
		entry := d.entryFromResponse(resp)
		entry.Status = resp.status
		entry.Tags = append(entry.Tags, addressTags(path, cacheKey)...)
		entry = d.store(c, cacheKey, entry)
		return d.writeEntry(c, entry, method == http.MethodHead)
	}
	// A stylesheet or a page that is not found is never stored, so it could not
	// have been a hit. A failed render was a page the cache did not have.
	if resp.status < 500 {
		logging.SetCacheStatus(c, "bypass")
	}
	d.setCDNTags(c, parseTags(resp.header.Get("X-Cache-Tags")))
	if err := writeOriginResponse(c, resp, method == http.MethodHead); err != nil {
		return err
	}
	if location := resp.header.Get(fiber.HeaderLocation); visitorQuery != "" && isSlashRedirect(escapePathBytes(path), location) {
		c.Set(fiber.HeaderLocation, location+"?"+visitorQuery)
	}
	return nil
}

// isDevModulePath reports an address that only `astro dev` serves. Vite reads
// the query there: it names the part of an .astro file that a script comes
// from. A page address ends in a slash, so none of them match.
func isDevModulePath(path string) bool {
	if strings.HasSuffix(path, "/") {
		return false
	}
	return strings.HasPrefix(path, "/@") || strings.HasPrefix(path, "/src/") || strings.HasPrefix(path, "/node_modules/")
}

// serveCleanPath sends a visitor to path, the one address of the page they asked
// for. The redirect is temporary and not stored: a browser keeps a permanent one
// without asking again, and would then miss a redirect an editor adds later for
// the address it came from.
func serveCleanPath(c fiber.Ctx, path string) error {
	location := escapePathBytes(path)
	if query := c.Request().URI().QueryString(); len(query) > 0 {
		location += "?" + string(query)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderLocation, location)
	return c.SendStatus(fiber.StatusFound)
}

// isSlashRedirect reports whether location is path with only its trailing
// slashes changed: Astro's own redirect, which keeps the query it was sent.
func isSlashRedirect(path, location string) bool {
	return location != path && strings.HasPrefix(location, "/") &&
		strings.TrimRight(location, "/") == strings.TrimRight(path, "/")
}

// urlParserPath changes a path as a browser-style URL parser does.
var urlParserPath = strings.NewReplacer(`\`, "/", "\t", "", "\n", "", "\r", "")

// otherImagePath reports a path the renderer could route to its image endpoint
// although the front door does not see /_image/. raw is the path as it was sent,
// and path is how the front door reads it and passes it on; the two differ when
// an escape is malformed. Astro decodes a path until it stops changing and reads
// repeated slashes as one, so an escaped percent sign can hide the name. Site
// paths never need one.
func otherImagePath(raw, path string) bool {
	for _, p := range []string{raw, path} {
		if strings.Contains(p, "%25") {
			return true
		}
		for range 10 {
			next, err := url.PathUnescape(p)
			if err != nil || next == p {
				break
			}
			p = next
		}
		if strings.HasPrefix(p, "/_image") && p != "/_image/" {
			return true
		}
		clean := pathpkg.Clean("/" + urlParserPath.Replace(p))
		if strings.HasPrefix(clean, "/_image") && path != "/_image/" {
			return true
		}
	}
	return false
}

func (d *frontDoor) handleImage(c fiber.Ctx, method string) error {
	rawQuery := string(c.Request().URI().QueryString())
	query, purgeable, ok := canonicalImageQuery(rawQuery, d.imagePublicBase)
	if !ok {
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusBadRequest).SendString("Bad request\n")
	}
	cacheControl := imageCacheControl
	// A purge lists one spelling of the address, the path included.
	if d.cdnPurgesByURL && (!purgeable || pathAsSent(c).raw != "/_image/") {
		cacheControl = unlistedImageCacheControl
	}
	// The renderer receives the same canonical query the cache is keyed by.
	c.Request().URI().SetQueryString(query)
	key := c.Path() + "?" + query
	if entry, ok, err := d.cache.Get(requestContext(c), key); err == nil && ok && d.fresh(entry) {
		logging.SetCacheStatus(c, "hit")
		return d.writeImageEntry(c, entry, cacheControl, method == http.MethodHead)
	}
	if decision := d.imageLimiter.allow(ClientKey(c, d.trustedProxies)); !decision.allowed {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(max(int(math.Ceil(decision.retryAfter.Seconds())), 1)))
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusTooManyRequests).SendString("Too many requests\n")
	}
	logging.SetCacheStatus(c, "miss")
	upstreamMethod := method
	if method == http.MethodHead {
		upstreamMethod = http.MethodGet
	}
	resp, err := d.group.Do(http.MethodGet+" "+key, func() (*originResponse, error) {
		// Waiting for a slot takes at most half the timeout, so a request that
		// gets one still has time for the render itself.
		wait := time.NewTimer(d.timeout / 2)
		defer wait.Stop()
		select {
		case d.imageRenders <- struct{}{}:
		case <-wait.C:
			return nil, errImageRendersBusy
		case <-requestContext(c).Done():
			return nil, requestContext(c).Err()
		}
		defer func() { <-d.imageRenders }()
		return d.fetch(c, upstreamMethod)
	})
	if errors.Is(err, errImageRendersBusy) {
		c.Set(fiber.HeaderRetryAfter, "1")
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusServiceUnavailable).SendString("Busy\n")
	}
	if err != nil || resp == nil {
		return badGateway(c)
	}
	if resp.status == http.StatusOK && shareable(resp.header) {
		entry := d.entryFromResponse(resp)
		// A resized image never changes for the same URL, in any renderer build.
		entry.ExpiresAt, entry.Build = entry.StoredAt.Add(imageCacheTTL), ""
		// The renderer sends no cache tags for images; deleting the media
		// purges media:<id>, and the id is the source file's name.
		if tag := mediaTag(c.Query("href")); tag != "" {
			entry.Tags = append(entry.Tags, tag)
		}
		entry = d.store(c, key, entry)
		return d.writeImageEntry(c, entry, cacheControl, method == http.MethodHead)
	}
	if tag := mediaTag(c.Query("href")); tag != "" {
		d.setCDNTags(c, []string{tag})
	}
	return writeOriginResponse(c, resp, method == http.MethodHead)
}

// Each transform costs the renderer a full decode of the original, so only
// the exact URLs the site's images use are passed on: one of the srcset
// widths in web/src/lib/media.ts: WebP for pages, PNG for the site icon,
// at quality 85. That leaves a fixed set of copies per image for the cache to hold.
var imageWidths = []string{"640", "750", "828", "960", "1080", "1280", "1600", "1920"}
var iconWidths = []string{"32", "180"}

const (
	imageFormat  = "webp"
	imageQuality = "85"
	// imageRenderRate is the per-client budget, per minute, for image copies
	// the cache does not hold yet.
	imageRenderRate = 120
	// imageRenderConcurrency caps the copies the renderer makes at once, since
	// each decodes a whole original.
	imageRenderConcurrency = 4
)

var errImageRendersBusy = errors.New("image renders busy")

// ImagePaths returns the /_image/ path of every resized copy the site can link
// for the media file at href, a /media/ path or a public media object URL,
// written as web/src/lib/image-service.ts writes them: Astro orders the query
// href, w, q, f, and a CDN caches each spelling separately. Each version, the
// file's 8-hex v parameter, adds the copies the site links with &v= after f;
// a version of any other shape is skipped.
func ImagePaths(href string, versions ...string) []string {
	href = url.QueryEscape(href)
	paths := make([]string, 0, (len(imageWidths)+len(iconWidths))*(1+len(versions)))
	for _, width := range imageWidths {
		paths = append(paths, "/_image/?href="+href+"&w="+width+"&q="+imageQuality+"&f="+imageFormat)
	}
	for _, width := range iconWidths {
		paths = append(paths, "/_image/?href="+href+"&w="+width+"&q="+imageQuality+"&f=png")
	}
	for _, v := range versions {
		if !imageVersion.MatchString(v) {
			continue
		}
		for _, width := range imageWidths {
			paths = append(paths, "/_image/?href="+href+"&w="+width+"&q="+imageQuality+"&f="+imageFormat+"&v="+v)
		}
		for _, width := range iconWidths {
			paths = append(paths, "/_image/?href="+href+"&w="+width+"&q="+imageQuality+"&f=png&v="+v)
		}
	}
	return paths
}

// imageVersion is the optional v parameter: the first 8 hex characters of the
// file's sha256, which the site adds so a replaced file gets new URLs.
var imageVersion = regexp.MustCompile(`^[0-9a-f]{8}$`)

// canonicalImageQuery validates a /_image/ query and returns it re-encoded in
// sorted order, so the same transform always has one cache key. The version v
// is checked for its shape only and left out of the result: every v shares the
// one cache entry and the renderer never sees it. purgeable is true only for
// the exact unversioned spelling ImagePaths writes, the one a purge by URL can
// always list.
func canonicalImageQuery(raw, publicBase string) (query string, purgeable, ok bool) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "", false, false
	}
	if version, ok := values["v"]; ok {
		if len(version) != 1 || !imageVersion.MatchString(version[0]) {
			return "", false, false
		}
		values.Del("v")
	}
	if len(values) != 4 {
		return "", false, false
	}
	for _, list := range values {
		if len(list) != 1 {
			return "", false, false
		}
	}
	width := values.Get("w")
	format := values.Get("f")
	validFormat := (slices.Contains(imageWidths, width) && format == imageFormat) || (slices.Contains(iconWidths, width) && format == "png")
	if !imageHref(values.Get("href"), publicBase) || !validFormat || values.Get("q") != imageQuality {
		return "", false, false
	}
	listed := "href=" + url.QueryEscape(values.Get("href")) + "&w=" + width + "&q=" + imageQuality + "&f=" + format
	return values.Encode(), raw == listed, true
}

// imageHref accepts only an uploaded media file, written the one way the
// site writes it: a /media/.../<uuid>.<ext> path, which the renderer reads
// from its own media origin, or a URL under the public media origin. Any other
// spelling of the same file is refused, so each copy has one cache key and
// the renderer is never asked to fetch from anywhere else.
func imageHref(href, publicBase string) bool {
	u, err := url.Parse(href)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		u.RawPath != "" || u.String() != href || strings.ContainsAny(href, "\\\x00") {
		return false
	}
	// The file name must be the id exactly as storage writes it: uuid.Parse
	// also takes upper case and other uuid forms.
	name := pathpkg.Base(u.Path)
	ext := pathpkg.Ext(name)
	if pathpkg.Clean(u.Path) != u.Path || ext != strings.ToLower(ext) || mediaTag(href) != "media:"+strings.TrimSuffix(name, ext) {
		return false
	}
	if u.Scheme == "" && u.Host == "" {
		return strings.HasPrefix(u.Path, "/media/") && !storage.HasPendingSegment(u.Path)
	}
	defaultPort := map[string]string{"http": "80", "https": "443"}[u.Scheme]
	// Pending uploads can still be rewritten through their signed URL, so their
	// bytes must never be cached for an image's year.
	return publicBase != "" && strings.HasPrefix(href, publicBase) && defaultPort != "" &&
		u.Host == strings.ToLower(u.Host) && u.Port() != defaultPort &&
		!storage.HasPendingSegment(strings.TrimPrefix(href, publicBase))
}

// mediaTag returns media:<id> for an href whose file name is <id>.<ext>, as
// media storage keys are.
func mediaTag(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	name := pathpkg.Base(u.Path)
	id, err := uuid.Parse(strings.TrimSuffix(name, pathpkg.Ext(name)))
	if err != nil {
		return ""
	}
	return "media:" + id.String()
}

// requestContext is cancellation-aware when the host supports it. Fiber v3's
// default context does not cancel, but using it keeps this correct for custom
// contexts and tests.
func requestContext(c fiber.Ctx) context.Context {
	if ctx := c.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func (d *frontDoor) serveRedirect(c fiber.Ctx, redirect redirects.Redirect) error {
	if d.redirectHits != nil {
		d.redirectHits.RecordHit(redirect.ID)
	}
	// Settings and language writes change redirects too, and publish only site.
	d.setCDNTags(c, []string{"redirects", "site"})
	if redirect.Status < fiber.StatusBadRequest {
		d.setCacheControl(c, cachelifetime.Redirects, 0)
	}
	return writeRedirect(c, redirect)
}

// findRedirect returns the redirect rule for a request to path, if any. A rule
// for the very path that was sent comes first. Callers serve a rule ahead of the
// site, except one marked OnlyWhenMissing, which waits for the site to answer
// 404 (see serveFallbackRedirect).
func (d *frontDoor) findRedirect(c fiber.Ctx, sent, path string) (redirects.Redirect, bool) {
	if d.redirects == nil {
		return redirects.Redirect{}, false
	}
	redirect, err := d.redirects.GetBySourcePath(requestContext(c), sent)
	if err != nil && sent != path {
		redirect, err = d.redirects.GetBySourcePath(requestContext(c), path)
	}
	return redirect, err == nil
}

// serveFallbackRedirect serves an OnlyWhenMissing rule in place of a 404,
// filed under path's address tags as well as redirects: a later publish at
// path then purges the CDN's copy and the page takes over.
func (d *frontDoor) serveFallbackRedirect(c fiber.Ctx, redirect redirects.Redirect, path string, extraTags ...string) error {
	if d.redirectHits != nil {
		d.redirectHits.RecordHit(redirect.ID)
	}
	tags := append(append([]string{"redirects"}, extraTags...), addressTags(path, path)...)
	d.setCDNTags(c, tags)
	// A browser keeps a 301 without asking again, and no purge reaches it:
	// once a page is published at path, the visitor must get the page.
	c.Set(fiber.HeaderCacheControl, "no-store")
	return writeRedirect(c, redirect)
}

// encodeLocationTarget percent-encodes the raw non-ASCII bytes of a redirect
// target with uppercase hex digits, the canonical network spelling a Location
// header carries. ASCII targets, and escapes already in one, are unchanged.
func encodeLocationTarget(target string) string {
	nonASCII := false
	for i := 0; i < len(target); i++ {
		if target[i] >= 0x80 {
			nonASCII = true
			break
		}
	}
	if !nonASCII {
		return target
	}
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(target))
	for i := 0; i < len(target); i++ {
		c := target[i]
		if c < 0x80 {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&15])
		}
	}
	return b.String()
}

func writeRedirect(c fiber.Ctx, redirect redirects.Redirect) error {
	switch redirect.Status {
	case 301, 302, 307:
		c.Set(fiber.HeaderLocation, encodeLocationTarget(redirect.Target))
		return c.SendStatus(redirect.Status)
	case 410, 451:
		return c.SendStatus(redirect.Status)
	default:
		return c.SendStatus(fiber.StatusBadGateway)
	}
}

func (d *frontDoor) entryFromResponse(resp *originResponse) Entry {
	header := cloneHeader(resp.header)
	header.Del("X-Cache-Tags")
	removeHopHeaders(header)
	sum := sha256.Sum256(resp.body)
	return Entry{
		Body:       append([]byte(nil), resp.body...),
		Header:     header,
		Tags:       parseTags(resp.header.Get("X-Cache-Tags")),
		ETag:       `"` + hex.EncodeToString(sum[:]) + `"`,
		StoredAt:   d.now(),
		Generation: resp.generation,
		Build:      resp.build,
	}
}

func (d *frontDoor) writeEntry(c fiber.Ctx, entry Entry, head bool) error {
	copyHeaders(c, entry.Header)
	if d.cdnPurgesByURL && c.OriginalURL() != c.Path() {
		// A purge lists only the address itself, without a query and in one
		// spelling, so the CDN has to ask before it serves this copy.
		c.Set(fiber.HeaderCacheControl, revalidateCacheControl)
	} else {
		staleIfError := pageStaleIfError
		if slices.ContainsFunc(entry.Tags, isEntryTag) {
			staleIfError = entryStaleIfError
		}
		d.setCacheControl(c, d.responseKind(c, c.Path(), entry), staleIfError)
	}
	d.setCDNTags(c, entry.Tags)
	if entry.Purged {
		d.keepOutOfCaches(c)
	}
	if entry.Status != 0 {
		return c.SendStatus(entry.Status)
	}
	c.Set(fiber.HeaderETag, entry.ETag)
	if matchesETag(c.Get(fiber.HeaderIfNoneMatch), entry.ETag) {
		c.Response().Header.Del(fiber.HeaderContentLength)
		return c.SendStatus(fiber.StatusNotModified)
	}
	if head {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.Status(fiber.StatusOK).Send(entry.Body)
}

func (d *frontDoor) writeImageEntry(c fiber.Ctx, entry Entry, cacheControl string, head bool) error {
	copyHeaders(c, entry.Header)
	c.Set(fiber.HeaderCacheControl, cacheControl)
	d.setCDNTags(c, entry.Tags)
	if entry.Purged {
		d.keepOutOfCaches(c)
	}
	c.Set(fiber.HeaderETag, entry.ETag)
	if matchesETag(c.Get(fiber.HeaderIfNoneMatch), entry.ETag) {
		c.Response().Header.Del(fiber.HeaderContentLength)
		return c.SendStatus(fiber.StatusNotModified)
	}
	if head {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.Status(fiber.StatusOK).Send(entry.Body)
}

// cdnTagBudget keeps the tag header well under the 16 KiB that Cloudflare and
// Fastly index; past it they drop the remaining tags without an error.
const cdnTagBudget = 4096

// CDNFallbackTag stands in for a tag list over cdnTagBudget. The cdn publisher
// purges it on every publish, so such a page is purged too often, never too little.
const CDNFallbackTag = "every-publish"

// setCDNTags lets a CDN in front file the response under the tags a publish
// purges, so it never keeps a copy the CMS cannot purge.
func (d *frontDoor) setCDNTags(c fiber.Ctx, tags []string) {
	if d.cdnTagHeader == "" || len(tags) == 0 {
		return
	}
	value := strings.Join(tags, d.cdnTagSep)
	if len(value) > cdnTagBudget {
		value = CDNFallbackTag
	}
	c.Set(d.cdnTagHeader, value)
}

// cdnTagSeparator joins tags the way the named header expects: Fastly's
// Surrogate-Key is space-separated, Cache-Tag and Edge-Cache-Tag use commas.
func cdnTagSeparator(header string) string {
	if strings.EqualFold(header, "Surrogate-Key") {
		return " "
	}
	return ","
}

func writeOriginResponse(c fiber.Ctx, resp *originResponse, head bool) error {
	header := cloneHeader(resp.header)
	header.Del("X-Cache-Tags")
	removeHopHeaders(header)
	copyHeaders(c, header)
	body := resp.body
	if head {
		body = nil
	}
	return c.Status(resp.status).Send(body)
}

func badGateway(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	return c.Status(fiber.StatusBadGateway).Send([]byte("Bad gateway\n"))
}

// shareable reports whether one visitor's response may be stored and served to
// everyone: never one that sets a cookie or that the renderer marked private.
func shareable(header http.Header) bool {
	if len(header.Values("Set-Cookie")) > 0 {
		return false
	}
	control := strings.ToLower(strings.Join(header.Values("Cache-Control"), ","))
	return !strings.Contains(control, "private") && !strings.Contains(control, "no-store")
}

func parseTags(value string) []string {
	var tags []string
	for _, tag := range strings.Split(value, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func isHTML(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "text/html")
}

func matchesETag(header, etag string) bool {
	etag = strings.TrimPrefix(etag, "W/")
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

func cloneHeader(header http.Header) http.Header {
	out := make(http.Header, len(header))
	for key, values := range header {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func copyHeaders(c fiber.Ctx, header http.Header) {
	for key, values := range header {
		if skipResponseHeader(key) {
			continue
		}
		for _, value := range values {
			c.Response().Header.Add(key, value)
		}
	}
}

func skipResponseHeader(key string) bool {
	switch strings.ToLower(key) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return false
}

func removeHopHeaders(header http.Header) {
	for key := range header {
		if skipResponseHeader(key) {
			header.Del(key)
		}
	}
}

type originResponse struct {
	status int
	header http.Header
	body   []byte
	path   string // the origin path that produced it, when it differs by negotiation
	// generation is the cache's purge generation before the request was sent.
	generation uint64
	build      string // the renderer build that made it; empty from the API
}

func (d *frontDoor) fetch(c fiber.Ctx, method string) (*originResponse, error) {
	return d.fetchPath(c, method, c.Path())
}

// htmlWithoutMirror finds the cached HTML of a page that has no markdown mirror
// for a request that asked for markdown. An entry page has one unless the site
// turned Markdown copies off, which leaves its HTML without the alternate Link.
func (d *frontDoor) htmlWithoutMirror(c fiber.Ctx, path, upstreamPath string) (Entry, bool) {
	if upstreamPath == path {
		return Entry{}, false
	}
	entry, ok, err := d.cache.Get(requestContext(c), path)
	if err != nil || !ok {
		return Entry{}, false
	}
	if hasMarkdownLink(entry.Header, upstreamPath) {
		return Entry{}, false
	}
	return entry, true
}

// fetchNegotiated asks for the markdown mirror when the visitor prefers it, and
// falls back to the HTML page when the path has no mirror (only entries do).
func (d *frontDoor) fetchNegotiated(c fiber.Ctx, method, path, upstreamPath string) (*originResponse, error) {
	resp, err := d.fetchPath(c, method, upstreamPath)
	if err == nil && resp.status == http.StatusNotFound && upstreamPath != path {
		resp, err = d.fetchPath(c, method, path)
		if resp != nil {
			resp.path = path
		}
		return resp, err
	}
	if resp != nil {
		resp.path = upstreamPath
	}
	return resp, err
}

func (d *frontDoor) fetchPath(c fiber.Ctx, method, requestPath string) (*originResponse, error) {
	if d.metrics == nil || !d.metrics.recordsRender() {
		return d.fetchPathFrom(d.origin, c, method, requestPath, false)
	}
	start := time.Now()
	resp, err := d.fetchPathFrom(d.origin, c, method, requestPath, false)
	if err == nil {
		d.metrics.recordRender(requestContext(c), time.Since(start))
	}
	return resp, err
}

func (d *frontDoor) fetchAPIPath(c fiber.Ctx, method, requestPath string) (*originResponse, error) {
	return d.fetchPathFrom(d.apiOrigin, c, method, requestPath, false)
}

func (d *frontDoor) handleOAuthAPI(c fiber.Ctx) error {
	networkPath := netaccess.PathKey(c.Path())
	if d.networkAccess != nil && !d.networkAccessOff && networkPath != "/.well-known/oauth-protected-resource" && networkPath != "/.well-known/oauth-authorization-server" {
		rule, ready := d.networkAccess.Current()
		if !ready {
			c.Set(fiber.HeaderCacheControl, "no-store")
			return c.SendStatus(fiber.StatusServiceUnavailable)
		}
		address := ClientIP(c, d.trustedProxies)
		// The token exchange is a program's request with or without a bearer
		// header; the consent page is always a person's.
		decision := CheckNetworkAndGateway(c.Context(), address, d.trustedProxies, networkPath == "/oauth/token", rule, d.networkGateway, GatewayPassValues(c, rule.Gateway.Provider))
		now := d.now().UTC()
		subject := ""
		if decision.NetworkDenied || decision.GatewayDenied {
			subject = d.networkAccessSubjects.Name(c.Context(), address, c.Get(fiber.HeaderAuthorization), c.Cookies(auth.SessionCookieName))
		}
		RecordAccessAttempt(d.networkAccessCounter, d.networkAccess.Configured(), rule, decision, address, "oauth", subject, now)
		if !decision.Allowed() {
			c.Set(fiber.HeaderCacheControl, "no-store")
			if decision.Refusal == "gateway" {
				slog.DebugContext(c.Context(), "sign-in gateway pass refused", "event", "netaccess.gateway_pass_refused", "reason", decision.Gateway.Reason)
				if networkPath == "/oauth/authorize" {
					status, page := GatewayRefusalPage(decision.GatewayUnavailable())
					c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
					return c.Status(status).SendString(page)
				}
				if decision.GatewayUnavailable() {
					return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"type": "about:blank", "status": 503, "title": "Service Unavailable", "code": "gateway_unavailable"}, "application/problem+json")
				}
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"type": "about:blank", "status": 403, "title": "Forbidden", "code": "gateway_required"}, "application/problem+json")
			}
			if networkPath == "/oauth/authorize" {
				c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
				return c.Status(fiber.StatusForbidden).SendString("<!doctype html><html lang=\"en\"><title>Network not allowed</title><h1>Network not allowed</h1><p>Connect to an allowed network to continue.</p></html>")
			}
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"type": "about:blank", "status": 403, "title": "Forbidden", "code": "network_not_allowed", "address": address}, "application/problem+json")
		}
	}
	logging.SetCacheStatus(c, "bypass")
	resp, err := d.fetchPathFrom(d.apiOrigin, c, c.Method(), c.Path(), true)
	if err != nil {
		return badGateway(c)
	}
	return writeOriginResponse(c, resp, c.Method() == http.MethodHead)
}

// siteKeyLocal marks a request whose fetch may carry the site key. Only a
// search that the door's own limiter allowed sets it.
type siteKeyLocal struct{}

// escapePathBytes escapes the bytes net/url refuses in an encoded path. With one
// of them left in, URL.String encodes the decoded path again, and an escaped
// slash reaches the renderer as a real one.
func escapePathBytes(path string) string {
	var b strings.Builder
	for i := range len(path) {
		if c := path[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("\"#<>?\\^`{|}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (d *frontDoor) fetchPathFrom(origin *url.URL, c fiber.Ctx, method, requestPath string, preserveCredentials bool) (*originResponse, error) {
	target := *origin
	// requestPath is still percent-encoded; setting it as Path alone would
	// encode it a second time (%D7 would reach the renderer as %25D7).
	target.RawPath = joinPaths(origin.EscapedPath(), escapePathBytes(requestPath))
	if unescaped, err := url.PathUnescape(target.RawPath); err == nil {
		target.Path = unescaped
	} else {
		target.Path, target.RawPath = joinPaths(origin.Path, requestPath), ""
	}
	target.RawQuery = string(c.Request().URI().QueryString())

	// Read before the request: a purge that lands while the origin renders must
	// still count against this response.
	generation, _ := d.cache.Generation(requestContext(c))

	var body io.Reader
	if method != http.MethodGet && method != http.MethodHead {
		body = bytes.NewReader(c.Body())
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if preserveCredentials && d.oauthInProcess {
		req = req.WithContext(context.WithValue(req.Context(), frontDoorClientKeyContextKey{}, ClientIP(c, d.trustedProxies)))
	}
	copyRequestHeaders(req, c)
	// Only this door sets either in-memory proof; a visitor's copy never passes.
	req.Header.Del(SiteKeyHeader)
	req.Header.Del(NetworkCheckedHeader)
	if !preserveCredentials && d.siteKey != "" && c.Locals(siteKeyLocal{}) != nil {
		req.Header.Set(SiteKeyHeader, d.siteKey)
	}
	if preserveCredentials && d.oauthInProcess && d.networkAccess != nil && !d.networkAccessOff && d.networkKey != "" {
		req.Header.Set(NetworkCheckedHeader, d.networkKey)
	}
	commentForm := c.Locals(commentFormRequest{}) != nil
	if !preserveCredentials && (method == http.MethodGet || method == http.MethodHead || commentForm) {
		// A page render may be shared with every visitor, and a comment form is
		// anonymous, so neither may depend on who asked: no credentials, and no
		// conditional or partial requests.
		for _, name := range []string{"Cookie", "Authorization", "If-None-Match", "If-Modified-Since", "Range"} {
			req.Header.Del(name)
		}
	}
	req.Header.Set("X-Forwarded-Host", c.Host())
	req.Header.Set("X-Forwarded-Proto", c.Scheme())
	// The visitor behind this door's trusted proxies, not the proxy itself, for
	// the upstream's own use. The API ignores it unless this door is in
	// TRUSTED_PROXIES, which it should not be: the site key exempts its searches
	// instead. A copy the visitor sent never passes, even with no address to set.
	req.Header.Del("X-Forwarded-For")
	if ip := publicAPIClientIP(c, d.trustedProxies); net.ParseIP(ip) != nil {
		req.Header.Set("X-Forwarded-For", ip)
	}

	client := d.client
	if preserveCredentials {
		client = d.oauthClient
	}
	asked := d.rendersAsked.Add(1)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	header := cloneHeader(resp.Header)
	if loc, err := url.Parse(header.Get("Location")); err == nil && loc.Host != "" && loc.Host == origin.Host {
		// The upstream service is private: point the visitor at the same path on this site.
		public := *loc
		public.Scheme, public.Host, public.User = "", "", nil
		// All leading slashes go: "//host/x" would send the visitor to another site.
		public.Path = "/" + strings.TrimLeft(strings.TrimPrefix(loc.Path, strings.TrimSuffix(origin.Path, "/")), "/")
		public.RawPath = ""
		header.Set("Location", public.String())
	}
	addMarkdownHeaders(header, c.Path())
	build := header.Get(rendererBuildHeader)
	header.Del(rendererBuildHeader)
	if build != "" {
		d.sawBuild(seenBuild{name: build, asked: asked})
	}
	return &originResponse{status: resp.StatusCode, header: header, body: data, generation: generation, build: build}, nil
}

func copyRequestHeaders(req *http.Request, c fiber.Ctx) {
	for key, values := range c.GetHeaders() {
		switch strings.ToLower(key) {
		case "host", "content-length", "accept-encoding", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
}

func joinPaths(base, path string) string {
	if base == "" || base == "/" {
		return path
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(path, "/")
}

type renderCall struct {
	done chan struct{}
	resp *originResponse
	err  error
}

var errRenderPanicked = errors.New("render panicked")

type renderGroup struct {
	mu    sync.Mutex
	calls map[string]*renderCall
}

// Do makes concurrent misses for one URL render once; every waiter receives
// the same origin result when it is shareable, and renders its own otherwise.
func (g *renderGroup) Do(key string, fn func() (*originResponse, error)) (*originResponse, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*renderCall)
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-call.done
		// A response meant for one visitor (a cookie, private) is not handed to others.
		if call.resp != nil && !shareable(call.resp.header) {
			return fn()
		}
		return call.resp, call.err
	}
	call := &renderCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	// Deferred so a panic in fn, once recovered, cannot leave waiters blocked.
	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(call.done)
	}()
	call.err = errRenderPanicked
	call.resp, call.err = fn()
	return call.resp, call.err
}
