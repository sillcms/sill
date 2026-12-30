package sitecache

import (
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

// The encoded form body limit is the largest form the browser lets through: its
// maxlength of 10,000 counts UTF-16 units, each at most three bytes, and
// percent-encoding writes each byte as three. The other fields fit in the rest.
// A comment that is too long then gets the form back with its text.
const commentFormBodyLimit = 96 << 10

// One visitor may open or send a few forms, but never use the uncached form as
// a way to repeat database writes. Both use the sign-in limiter in memory.
const (
	commentFormAddressRate = 30
	commentFormEntryRate   = 10
	// The thank-you page has its own allowance: a comment that was stored must
	// not end in a 429. It is twice what the form allows to send, so windows
	// that start at different times cannot refuse one either.
	commentSentRate   = 2 * commentFormAddressRate
	commentFormWindow = 15 * time.Minute
)

type commentFormRequest struct{}

func commentFormPath(path string) (entryID, page string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "_comments" || parts[3] == "" {
		return "", "", false
	}
	id, err := uuid.Parse(parts[2])
	if err != nil || id.String() != parts[2] {
		return "", "", false
	}
	if parts[3] != "new" && parts[3] != "sent" {
		return "", "", false
	}
	return parts[2], parts[3], true
}

// handleComments is the only uncached visitor-writing path of the front door.
// It deliberately repeats no redirect, page-cache or static-file logic.
func (d *frontDoor) handleComments(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	entryID, page, ok := commentFormPath(c.Path())
	if !ok {
		return c.SendStatus(fiber.StatusNotFound)
	}
	static := d.staticMode(c)
	if static && d.publicInteractiveOrigin == "" {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if d.siteBehavior != nil {
		if behavior, err := d.siteBehavior(requestContext(c)); err == nil && behavior.MaintenanceMode {
			return serveMaintenance(c, c.Method() == http.MethodHead)
		}
	}
	method := c.Method()
	reads := method == http.MethodGet || method == http.MethodHead
	writes := method == http.MethodPost && page == "new"
	if !reads && !writes {
		allow := "GET, HEAD"
		if page == "new" {
			allow += ", POST"
		}
		c.Set(fiber.HeaderAllow, allow)
		return c.SendStatus(fiber.StatusMethodNotAllowed)
	}
	if writes {
		if !d.commentFormSameSite(c, static) {
			return commentFormAnswer(c, fiber.StatusForbidden, "This comment form can only be sent from this site.", 0)
		}
		mediaType, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
		if err != nil || mediaType != "application/x-www-form-urlencoded" {
			return commentFormAnswer(c, fiber.StatusUnsupportedMediaType, "Send the comment form as a form.", 0)
		}
		if c.Request().Header.ContentLength() > commentFormBodyLimit || len(c.Body()) > commentFormBodyLimit {
			return commentFormAnswer(c, fiber.StatusRequestEntityTooLarge, "The comment is too large.", 0)
		}
	}
	client := ClientKey(c, d.trustedProxies)
	if page == "sent" {
		if decision := d.commentSentLimiter.Decide(client); !decision.Allowed {
			return commentFormAnswer(c, fiber.StatusTooManyRequests, "Too many requests from this address. Please try again later.", decision.RetryAfter)
		}
	} else if decision := d.commentLimiter.Decide(client); !decision.Allowed {
		return commentFormAnswer(c, fiber.StatusTooManyRequests, "Too many comment forms from this address. Please try again later.", decision.RetryAfter)
	} else if decision := d.commentEntryLimiter.Decide(client + "\x1f" + entryID); !decision.Allowed {
		return commentFormAnswer(c, fiber.StatusTooManyRequests, "Too many comment forms for this entry from this address. Please try again later.", decision.RetryAfter)
	}
	c.Locals(siteKeyLocal{}, true)
	c.Locals(commentFormRequest{}, true)
	c.RequestCtx().SetUserValue(commentFormRequest{}, true)
	// Astro makes trailing slashes canonical; the visitor still sees the
	// unprefixed form addresses issue #1194 names.
	upstreamPath := c.Path() + "/"
	resp, err := d.fetchPathFrom(d.origin, c, method, upstreamPath, false)
	if err != nil {
		return badGateway(c)
	}
	if err := writeOriginResponse(c, resp, method == http.MethodHead); err != nil {
		return err
	}
	replaceCacheHeaders(&c.Response().Header, d.cdnTagHeader, "no-store")
	return nil
}

// serveCommentAsset answers one asset the form page references when the static
// build has no file at that address. The rest of the renderer stays closed.
func (d *frontDoor) serveCommentAsset(c fiber.Ctx, method string) error {
	resp, err := d.fetchPathFrom(d.origin, c, method, c.Path(), false)
	if err != nil {
		return badGateway(c)
	}
	return writeOriginResponse(c, resp, method == http.MethodHead)
}

func commentAssetPath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/_astro/"); ok {
		for _, segment := range strings.Split(rest, "/") {
			if !commentAssetSegment(segment) {
				return false
			}
		}
		return true
	}
	name, ok := strings.CutPrefix(path, "/theme/")
	if !ok || !strings.HasSuffix(name, ".css") {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(name, ".css"), ".")
	if len(parts) > 2 || !commentAssetSegment(parts[0]) {
		return false
	}
	if len(parts) == 1 {
		return true
	}
	if len(parts[1]) != 6 {
		return false
	}
	for _, c := range parts[1] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func commentAssetSegment(segment string) bool {
	if segment == "" || segment[0] == '.' {
		return false
	}
	for _, c := range segment {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func commentFormAnswer(c fiber.Ctx, status int, message string, retryAfter time.Duration) error {
	if retryAfter > 0 {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(max(1, int(retryAfter.Seconds()+0.5))))
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
	title := http.StatusText(status)
	body := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>%s</title></head>
<body><main><h1>%s</h1><p>%s</p></main></body>
</html>`, title, title, message)
	return c.Status(status).SendString(body)
}

// commentFormSameSite is the POST origin check. Origin decides when present;
// without it a browser's Sec-Fetch-Site or Referer can prove the same site.
func (d *frontDoor) commentFormSameSite(c fiber.Ctx, static bool) bool {
	expected := d.siteURL
	if static {
		expected = d.publicInteractiveOrigin
	}
	if origin := strings.TrimSpace(c.Get(fiber.HeaderOrigin)); origin != "" {
		return sameCommentOrigin(origin, expected)
	}
	// A static site can route its own address here too, so there "same origin" does
	// not say which one.
	if secFetch := strings.ToLower(strings.TrimSpace(c.Get("Sec-Fetch-Site"))); secFetch == "same-origin" && !static {
		return true
	}
	return sameCommentOrigin(c.Get(fiber.HeaderReferer), expected)
}

func sameCommentOrigin(raw, site string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	expected, err := url.Parse(site)
	if err != nil || expected.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, expected.Scheme) && hostPort(u) == hostPort(expected)
}

// hostPort is the host of u with its port written out, because a browser leaves
// the scheme's own port out of Origin.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func newCommentLimiter(rate int, now func() time.Time) *auth.RateLimiter {
	limiter := auth.NewRateLimiter(rate, commentFormWindow)
	limiter.Now = now
	return limiter
}
