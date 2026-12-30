package sitecache

import (
	"bytes"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/logging"
	"gocms/api/internal/publicapi"
)

const (
	publicAPIPrefix     = publicapi.Prefix
	publicAPISearchPath = publicapi.Prefix + "/search"
	// Search results are kept only in the front door's own cache, which the
	// publish purge empties; a browser or CDN copy would outlive a publish.
	publicAPISearchCacheControl = "no-store"
	// publicAPISearchRate is the per-client budget, per minute, for searches the
	// front door cannot answer from its cache. Each one is a full-text query.
	publicAPISearchRate    = 30
	publicAPITag           = "public-api"
	publicAPICORSMethods   = "GET, HEAD, OPTIONS"
	publicAPIDiscoveryLink = `<` + publicapi.Prefix + `/openapi.json>; rel="service-desc"`
)

type publicAPIRateDecision struct {
	allowed    bool
	remaining  int
	resetAfter time.Duration
	retryAfter time.Duration
}

type publicAPIBucket struct {
	tokens  float64
	updated time.Time
	seen    time.Time
}

type publicAPIRateLimiter struct {
	mu        sync.Mutex
	rate      int
	now       func() time.Time
	buckets   map[string]*publicAPIBucket
	lastSweep time.Time
	max       int
	// overflow is shared by every new key while buckets is full, so a flood of
	// fresh keys is limited as one client and cannot evict anyone's budget.
	overflow *publicAPIBucket
}

// Client keys come from request addresses, so an attacker behind a trusted proxy
// can mint a new one per request; the map must not grow with them.
const publicAPIMaxBuckets = 100_000

func newPublicAPIRateLimiter(rate int, now func() time.Time) *publicAPIRateLimiter {
	return &publicAPIRateLimiter{rate: rate, now: now, buckets: map[string]*publicAPIBucket{}, max: publicAPIMaxBuckets}
}

func (l *publicAPIRateLimiter) allow(key string) publicAPIRateDecision {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) >= time.Minute {
		l.sweep(now)
	}
	bucket := l.buckets[key]
	if bucket == nil {
		if len(l.buckets) >= l.max {
			l.sweep(now)
		}
		if len(l.buckets) < l.max {
			bucket = &publicAPIBucket{tokens: float64(l.rate), updated: now}
			l.buckets[key] = bucket
		} else {
			if l.overflow == nil {
				l.overflow = &publicAPIBucket{tokens: float64(l.rate), updated: now}
			}
			bucket = l.overflow
		}
	}
	perSecond := float64(l.rate) / 60
	bucket.tokens = math.Min(float64(l.rate), bucket.tokens+now.Sub(bucket.updated).Seconds()*perSecond)
	bucket.updated = now
	bucket.seen = now

	decision := publicAPIRateDecision{}
	if bucket.tokens >= 1 {
		bucket.tokens--
		decision.allowed = true
	} else {
		decision.retryAfter = durationUntilToken(bucket.tokens, perSecond)
	}
	decision.remaining = int(math.Floor(bucket.tokens))
	if bucket.tokens < 1 {
		decision.resetAfter = durationUntilToken(bucket.tokens, perSecond)
	}
	return decision
}

func (l *publicAPIRateLimiter) sweep(now time.Time) {
	for key, bucket := range l.buckets {
		if now.Sub(bucket.seen) > 10*time.Minute {
			delete(l.buckets, key)
		}
	}
	l.lastSweep = now
}

func durationUntilToken(tokens, perSecond float64) time.Duration {
	if perSecond <= 0 {
		return time.Minute
	}
	return time.Duration(math.Ceil((1 - tokens) / perSecond * float64(time.Second)))
}

// publicAPIProblem answers in the same RFC 9457 shape as the API behind the
// front door, so clients see one error format whichever side refused them.
func publicAPIProblem(c fiber.Ctx, status int, code, detail string) error {
	return c.Status(status).JSON(fiber.Map{
		"type": "about:blank", "title": http.StatusText(status), "status": status,
		"detail": detail, "error": detail, "instance": c.Path(), "code": code,
		"request_id": logging.EnsureRequestID(c),
	}, "application/problem+json")
}

func (d *frontDoor) handlePublicAPI(c fiber.Ctx) error {
	logging.SetCacheStatus(c, "bypass")
	// Every publish purges the public API, whatever tags it carries.
	d.setCDNTags(c, publicAPIResponseTags(c.Path()))
	if c.Path() == publicAPISearchPath {
		// Runs after every exit, errors included: a search response may name an
		// entry that is unpublished a moment later, and only the front door's own
		// cache is purged on publish.
		defer c.Set(fiber.HeaderCacheControl, publicAPISearchCacheControl)
	}
	route, routeAllowed := publicapi.FrontDoorRoute(c.Path())
	if d.publicAPIOff || d.staticMode(c) || !routeAllowed {
		setPublicAPIHeaders(c)
		return publicAPIProblem(c, fiber.StatusNotFound, "not_found", "not found")
	}
	method := c.Method()
	if method == http.MethodOptions {
		setPublicAPIHeaders(c)
		return c.SendStatus(fiber.StatusNoContent)
	}
	if method != http.MethodGet && method != http.MethodHead {
		setPublicAPIHeaders(c)
		c.Set(fiber.HeaderAllow, publicAPICORSMethods)
		return publicAPIProblem(c, fiber.StatusMethodNotAllowed, "bad_request", "method not allowed")
	}

	key := ClientKey(c, d.trustedProxies)
	decision := d.publicAPILimiter.allow(key)
	if !decision.allowed {
		return publicAPIRateLimited(c, d.publicAPIRate, decision)
	}
	setPublicAPIRateHeaders(c, d.publicAPIRate, decision)

	args := c.Request().URI().QueryArgs()
	c.Request().URI().SetQueryString(route.CanonicalQuery(func(name string) (string, bool) {
		return string(args.Peek(name)), args.Has(name)
	}))
	if c.Path() == publicAPISearchPath {
		if query, ok := normalSearchQuery(c); ok {
			// The origin gets the normalised query too, so the response always
			// matches the key it is cached under.
			c.Request().URI().SetQueryString(query)
		}
	}
	// The origin is asked for the canonical path too, for the same reason.
	path := route.CanonicalPath(c.Path())
	cacheKey := path
	if query := string(c.Request().URI().QueryString()); query != "" {
		cacheKey += "?" + query
	}
	cached, cachedOK, cacheErr := d.cache.Get(requestContext(c), cacheKey)
	if cacheErr == nil && cachedOK && d.fresh(cached) {
		logging.SetCacheStatus(c, "hit")
		return d.writePublicAPIEntry(c, cached, method == http.MethodHead)
	}
	if c.Path() == publicAPISearchPath {
		if decision := d.searchLimiter.allow(key); !decision.allowed {
			if cacheErr == nil && cachedOK && !cached.Purged {
				logging.SetCacheStatus(c, "stale")
				return d.writePublicAPIEntry(c, cached, method == http.MethodHead)
			}
			return publicAPIRateLimited(c, publicAPISearchRate, decision)
		}
		c.Locals(siteKeyLocal{}, true)
	}
	logging.SetCacheStatus(c, "miss")

	upstreamMethod := method
	if method == http.MethodHead {
		upstreamMethod = http.MethodGet
	}
	resp, err := d.group.Do(http.MethodGet+" "+cacheKey, func() (*originResponse, error) {
		return d.fetchAPIPath(c, upstreamMethod, path)
	})
	if err != nil || (resp != nil && resp.status >= 500) {
		if entry, ok, lookupErr := d.cache.Get(requestContext(c), cacheKey); lookupErr == nil && ok && !entry.Purged {
			logging.SetCacheStatus(c, "stale")
			return d.writePublicAPIEntry(c, entry, method == http.MethodHead)
		}
	}
	if err != nil || resp == nil {
		setPublicAPIHeaders(c)
		return badGateway(c)
	}

	if resp.status == http.StatusNotFound || resp.status == http.StatusGone {
		_ = d.cache.Delete(requestContext(c), cacheKey)
	}
	if resp.status == http.StatusOK && shareable(resp.header) {
		entry := d.entryFromResponse(resp)
		http.Header(entry.Header).Del(fiber.HeaderXRequestID)
		entry.Tags = publicAPIResponseTags(c.Path())
		entry = d.store(c, cacheKey, entry)
		return d.writePublicAPIEntry(c, entry, method == http.MethodHead)
	}
	return writePublicAPIOriginResponse(c, resp, method == http.MethodHead)
}

// normalSearchQuery reduces a search to the parameters the API reads, so case,
// spacing, parameter order and extra parameters do not mint new cache keys.
// Text search configurations lowercase every token, so case never changes the
// result. An invalid limit is left for the API to refuse.
func normalSearchQuery(c fiber.Ctx) (string, bool) {
	limit, ok := publicapi.SearchRoute.Limit(c.Query(publicapi.QueryLimit))
	if !ok {
		return "", false
	}
	return publicapi.SearchRoute.EncodeQuery(map[string]string{
		publicapi.QueryQ:     strings.ToLower(strings.Join(strings.Fields(c.Query(publicapi.QueryQ)), " ")),
		publicapi.QueryLang:  c.Query(publicapi.QueryLang),
		publicapi.QueryLimit: strconv.Itoa(limit),
	}), true
}

// publicAPIResponseTags are the cache tags of a public API answer. Every
// answer purges with public-api; a comments answer also purges with the entry's
// own tag, which is the tag comment moderation queues.
func publicAPIResponseTags(path string) []string {
	tags := []string{publicAPITag}
	if raw, ok := strings.CutPrefix(path, publicAPIPrefix+"/comments/"); ok && !strings.Contains(raw, "/") {
		if id, err := uuid.Parse(raw); err == nil {
			tags = append(tags, "comments:"+id.String())
		}
	}
	return tags
}

func publicAPIRateLimited(c fiber.Ctx, rate int, decision publicAPIRateDecision) error {
	setPublicAPIRateHeaders(c, rate, decision)
	seconds := int(math.Ceil(decision.retryAfter.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	setPublicAPIHeaders(c)
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(seconds))
	return publicAPIProblem(c, fiber.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
}

func (d *frontDoor) writePublicAPIEntry(c fiber.Ctx, entry Entry, head bool) error {
	// The request id belongs to one visitor; entries cached before it was
	// stripped may still carry one.
	header := cloneHeader(entry.Header)
	header.Del(fiber.HeaderXRequestID)
	copyHeaders(c, header)
	if d.cdnPurgesByURL && strings.HasPrefix(c.Path(), publicAPIPrefix+"/comments/") && c.OriginalURL() != c.Path() {
		// A purge lists only the comment list's own address, without a query
		// and in one spelling, so the CDN has to ask before it serves this copy.
		c.Set(fiber.HeaderCacheControl, revalidateCacheControl)
	} else {
		d.setCacheControl(c, cachelifetime.PublicAPI, 0)
	}
	if entry.Purged {
		d.keepOutOfCaches(c)
	}
	c.Set(fiber.HeaderETag, entry.ETag)
	setPublicAPIHeaders(c)
	if matchesETag(c.Get(fiber.HeaderIfNoneMatch), entry.ETag) {
		c.Response().Header.Del(fiber.HeaderContentLength)
		return c.SendStatus(fiber.StatusNotModified)
	}
	if head {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.Status(fiber.StatusOK).Send(entry.Body)
}

func writePublicAPIOriginResponse(c fiber.Ctx, resp *originResponse, head bool) error {
	header := cloneHeader(resp.header)
	header.Set(fiber.HeaderLink, publicAPIDiscoveryLink)
	header.Set(fiber.HeaderAccessControlAllowOrigin, "*")
	header.Set(fiber.HeaderAccessControlAllowMethods, publicAPICORSMethods)
	header.Del(fiber.HeaderAccessControlAllowCredentials)
	out := *resp
	out.header = header
	return writeOriginResponse(c, &out, head)
}

func setPublicAPIHeaders(c fiber.Ctx) {
	c.Set(fiber.HeaderLink, publicAPIDiscoveryLink)
	c.Set(fiber.HeaderAccessControlAllowOrigin, "*")
	c.Set(fiber.HeaderAccessControlAllowMethods, publicAPICORSMethods)
	c.Response().Header.Del(fiber.HeaderAccessControlAllowCredentials)
}

func setPublicAPIRateHeaders(c fiber.Ctx, rate int, decision publicAPIRateDecision) {
	c.Set("RateLimit-Limit", strconv.Itoa(rate))
	c.Set("RateLimit-Remaining", strconv.Itoa(decision.remaining))
	c.Set("RateLimit-Reset", strconv.Itoa(int(math.Ceil(decision.resetAfter.Seconds()))))
}

func publicAPIClientIP(c fiber.Ctx, trusted []*net.IPNet) string {
	remote := c.IP()
	if remote == "" {
		return "unknown"
	}
	remoteIP := net.ParseIP(remote)
	if remoteIP == nil || !trustedProxyIP(remoteIP, trusted) {
		return remote
	}
	// Repeated lines are one list in the order they came: a proxy may add its
	// hop as a new last line.
	header := string(bytes.Join(c.Request().Header.PeekAll(fiber.HeaderXForwardedFor), []byte(",")))
	if header == "" {
		return remote
	}
	parts := strings.Split(header, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := net.ParseIP(strings.TrimSpace(parts[i]))
		if candidate == nil {
			return remote
		}
		if !trustedProxyIP(candidate, trusted) {
			return candidate.String()
		}
	}
	return remote
}

func trustedProxyIP(ip net.IP, trusted []*net.IPNet) bool {
	for _, network := range trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func parseTrustedProxies(values []string) ([]*net.IPNet, error) {
	out := make([]*net.IPNet, 0, len(values))
	for _, value := range values {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			return nil, err
		}
		out = append(out, network)
	}
	return out, nil
}
