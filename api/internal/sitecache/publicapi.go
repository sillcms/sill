package sitecache

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
)

const (
	publicAPIPrefix        = "/api/public/v1"
	publicAPICacheControl  = "public, max-age=60, stale-while-revalidate=300"
	publicAPICacheTTL      = time.Minute
	publicAPITag           = "public-api"
	publicAPICORSMethods   = "GET, HEAD, OPTIONS"
	publicAPIDiscoveryLink = `</api/public/v1/openapi.json>; rel="service-desc"`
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
	if d.static != nil || d.publicAPIOff || !publicAPIRouteAllowed(c.Path()) {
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
	setPublicAPIRateHeaders(c, d.publicAPIRate, decision)
	if !decision.allowed {
		seconds := int(math.Ceil(decision.retryAfter.Seconds()))
		if seconds < 1 {
			seconds = 1
		}
		setPublicAPIHeaders(c)
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(seconds))
		return publicAPIProblem(c, fiber.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
	}

	cacheKey := c.Path()
	if query := string(c.Request().URI().QueryString()); query != "" {
		cacheKey += "?" + query
	}
	if entry, ok, err := d.cache.Get(requestContext(c), cacheKey); err == nil && ok && fresh(entry, d.now()) {
		logging.SetCacheStatus(c, "hit")
		return d.writePublicAPIEntry(c, entry, method == http.MethodHead)
	}
	logging.SetCacheStatus(c, "miss")

	upstreamMethod := method
	if method == http.MethodHead {
		upstreamMethod = http.MethodGet
	}
	resp, err := d.group.Do(http.MethodGet+" "+cacheKey, func() (*originResponse, error) {
		return d.fetchAPIPath(c, upstreamMethod, c.Path())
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
		entry.ExpiresAt = entry.StoredAt.Add(publicAPICacheTTL)
		entry.Tags = []string{publicAPITag}
		_ = d.cache.Set(requestContext(c), cacheKey, entry)
		return d.writePublicAPIEntry(c, entry, method == http.MethodHead)
	}
	return writePublicAPIOriginResponse(c, resp, method == http.MethodHead)
}

func (d *frontDoor) writePublicAPIEntry(c fiber.Ctx, entry Entry, head bool) error {
	// The request id belongs to one visitor; entries cached before it was
	// stripped may still carry one.
	header := cloneHeader(entry.Header)
	header.Del(fiber.HeaderXRequestID)
	copyHeaders(c, header)
	c.Set(fiber.HeaderCacheControl, publicAPICacheControl)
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

func publicAPIRouteAllowed(path string) bool {
	switch path {
	case publicAPIPrefix + "/languages",
		publicAPIPrefix + "/entries",
		publicAPIPrefix + "/terms",
		publicAPIPrefix + "/openapi.json":
		return true
	}
	if rest, ok := strings.CutPrefix(path, publicAPIPrefix+"/entries/"); ok {
		return publicPathSegments(rest, 3)
	}
	if rest, ok := strings.CutPrefix(path, publicAPIPrefix+"/menus/"); ok {
		return publicPathSegments(rest, 2)
	}
	if rest, ok := strings.CutPrefix(path, publicAPIPrefix+"/terms/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 3 {
			return publicPathSegments(rest, 3)
		}
		return len(parts) == 4 && parts[3] == "entries" && publicPathSegments(strings.Join(parts[:3], "/"), 3)
	}
	return false
}

func publicPathSegments(path string, want int) bool {
	parts := strings.Split(path, "/")
	if len(parts) != want {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	return true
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
	header := c.Get(fiber.HeaderXForwardedFor)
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
