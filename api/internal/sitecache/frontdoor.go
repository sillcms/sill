package sitecache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

const defaultCacheTTL = 60 * time.Second

func cacheControlValue(ttl time.Duration) string {
	seconds := int64(ttl / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return fmt.Sprintf("public, s-maxage=%d, stale-while-revalidate=600", seconds)
}

// RedirectLookup is implemented by redirects.Store.
type RedirectLookup interface {
	GetBySourcePath(ctx context.Context, path string) (redirects.Redirect, error)
}

// NotFoundRecorder is implemented by redirects.Store.
type NotFoundRecorder interface {
	RecordNotFound(ctx context.Context, path string) (redirects.NotFound, error)
}

type Config struct {
	Origin     string
	Cache      Store
	Redirects  RedirectLookup
	NotFound   NotFoundRecorder
	HTTPClient *http.Client
	Timeout    time.Duration
	CacheTTL   time.Duration
	Now        func() time.Time
	Media      storage.Driver
	StaticDir  string
}

type frontDoor struct {
	origin       *url.URL
	cache        Store
	redirects    RedirectLookup
	notFound     NotFoundRecorder
	client       *http.Client
	timeout      time.Duration
	cacheTTL     time.Duration
	cacheControl string
	now          func() time.Time
	media        storage.Driver
	static       *staticFiles
	group        renderGroup
}

// NewApp builds the public Fiber front door. It deliberately has no admin or
// API routes; those stay on the API listener.
func NewApp(cfg Config) (*fiber.App, error) {
	originText := cfg.Origin
	if originText == "" {
		originText = "http://localhost:4321"
	}
	origin, err := url.Parse(originText)
	if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
		return nil, errors.New("RENDER_ORIGIN_URL must be an absolute http(s) URL")
	}
	cache := cfg.Cache
	if cache == nil {
		cache = OffStore{}
	}
	client := &http.Client{}
	if cfg.HTTPClient != nil {
		copied := *cfg.HTTPClient
		client = &copied
	}
	// The renderer's redirects (such as Astro adding a trailing slash) go to the
	// visitor; following them here would serve one page at two URLs.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultCacheTTL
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
	door := &frontDoor{
		origin: origin, cache: cache, redirects: cfg.Redirects, notFound: cfg.NotFound,
		client: client, timeout: timeout, cacheTTL: cacheTTL, cacheControl: cacheControlValue(cacheTTL),
		now: now, media: cfg.Media, static: static,
	}
	app := fiber.New(fiber.Config{Immutable: true})
	if cfg.Media != nil {
		app.Get("/media/*", door.serveMedia)
		app.Head("/media/*", door.serveMedia)
	}
	app.Use(func(c fiber.Ctx) error { return door.handle(c) })
	return app, nil
}

func (d *frontDoor) serveMedia(c fiber.Ctx) error {
	key := c.Params("*")
	r, err := d.media.Open(requestContext(c), key)
	if err != nil {
		c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
		return c.Status(fiber.StatusNotFound).SendString("Not found\n")
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return badGateway(c)
	}
	mimeType := storage.Sniff(data)
	c.Set(fiber.HeaderContentType, mimeType)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set(fiber.HeaderCacheControl, "public, max-age=31536000, immutable")
	if mimeType == "application/pdf" {
		c.Set(fiber.HeaderContentDisposition, "attachment")
	}
	if c.Method() == http.MethodHead {
		return c.Status(fiber.StatusOK).Send(nil)
	}
	return c.Send(data)
}

func (d *frontDoor) handle(c fiber.Ctx) error {
	method := c.Method()
	if d.static != nil {
		path := c.Path()
		if d.redirects != nil {
			redirect, err := d.redirects.GetBySourcePath(requestContext(c), path)
			if err == nil {
				return writeRedirect(c, redirect)
			}
		}
		if method != http.MethodGet && method != http.MethodHead {
			c.Set(fiber.HeaderAllow, "GET, HEAD")
			return c.SendStatus(fiber.StatusMethodNotAllowed)
		}
		return d.static.serve(c, path, method == http.MethodHead, d.notFound)
	}
	if method != http.MethodGet && method != http.MethodHead {
		resp, err := d.fetch(c, method)
		if err != nil {
			return badGateway(c)
		}
		return writeOriginResponse(c, resp, method == http.MethodHead)
	}

	path := c.Path()
	if d.redirects != nil {
		redirect, err := d.redirects.GetBySourcePath(requestContext(c), path)
		if err == nil {
			return writeRedirect(c, redirect)
		}
	}

	// The cache key is the path alone, so a request with a query string is never
	// cached or shared: it could otherwise store a query-specific page for everyone.
	if len(c.Request().URI().QueryString()) > 0 {
		resp, err := d.fetch(c, method)
		if err != nil {
			return badGateway(c)
		}
		return writeOriginResponse(c, resp, method == http.MethodHead)
	}

	if entry, ok, err := d.cache.Get(requestContext(c), path); err == nil && ok && fresh(entry, d.now()) {
		return d.writeEntry(c, entry, method == http.MethodHead)
	}

	// HEAD has the same representation headers as GET. Render it as GET so a
	// HEAD miss can fill the page cache, then suppress the body below.
	upstreamMethod := method
	if method == http.MethodHead {
		upstreamMethod = http.MethodGet
	}
	resp, err := d.group.Do(http.MethodGet+" "+path, func() (*originResponse, error) {
		return d.fetch(c, upstreamMethod)
	})

	if err != nil || (resp != nil && resp.status >= 500) {
		if entry, ok, lookupErr := d.cache.Get(requestContext(c), path); lookupErr == nil && ok {
			return d.writeEntry(c, entry, method == http.MethodHead)
		}
		if err != nil {
			return badGateway(c)
		}
	}
	if resp == nil {
		return badGateway(c)
	}

	if resp.status == http.StatusNotFound && d.notFound != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = d.notFound.RecordNotFound(ctx, path)
		cancel()
	}

	if resp.status == http.StatusOK && isHTML(resp.header.Get("Content-Type")) && shareable(resp.header) {
		entry := d.entryFromResponse(resp)
		_ = d.cache.Set(requestContext(c), path, entry)
		return d.writeEntry(c, entry, method == http.MethodHead)
	}
	return writeOriginResponse(c, resp, method == http.MethodHead)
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

func fresh(entry Entry, now time.Time) bool {
	return !entry.Purged && now.Before(entry.ExpiresAt)
}

func writeRedirect(c fiber.Ctx, redirect redirects.Redirect) error {
	switch redirect.Status {
	case 301, 302, 307:
		c.Set(fiber.HeaderLocation, redirect.Target)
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
	now := d.now()
	sum := sha256.Sum256(resp.body)
	return Entry{
		Body:      append([]byte(nil), resp.body...),
		Header:    header,
		Tags:      parseTags(resp.header.Get("X-Cache-Tags")),
		ETag:      `"` + hex.EncodeToString(sum[:]) + `"`,
		StoredAt:  now,
		ExpiresAt: now.Add(d.cacheTTL),
	}
}

func (d *frontDoor) writeEntry(c fiber.Ctx, entry Entry, head bool) error {
	copyHeaders(c, entry.Header)
	c.Set(fiber.HeaderCacheControl, d.cacheControl)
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
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if strings.HasPrefix(candidate, "W/") {
			candidate = strings.TrimPrefix(candidate, "W/")
		}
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
}

func (d *frontDoor) fetch(c fiber.Ctx, method string) (*originResponse, error) {
	target := *d.origin
	target.Path = joinPaths(d.origin.Path, c.Path())
	target.RawQuery = string(c.Request().URI().QueryString())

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
	copyRequestHeaders(req, c)
	if method == http.MethodGet || method == http.MethodHead {
		// A page render may be shared with every visitor, so it must not depend on
		// who asked: no credentials, and no conditional or partial requests.
		for _, name := range []string{"Cookie", "Authorization", "If-None-Match", "If-Modified-Since", "Range"} {
			req.Header.Del(name)
		}
	}
	req.Header.Set("X-Forwarded-Host", c.Host())
	req.Header.Set("X-Forwarded-Proto", c.Scheme())
	if ip := c.IP(); ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	header := cloneHeader(resp.Header)
	if loc, err := url.Parse(header.Get("Location")); err == nil && loc.Host != "" && loc.Host == d.origin.Host {
		// The renderer is private: point the visitor at the same path on this site.
		public := *loc
		public.Scheme, public.Host, public.User = "", "", nil
		public.Path = "/" + strings.TrimPrefix(strings.TrimPrefix(loc.Path, strings.TrimSuffix(d.origin.Path, "/")), "/")
		public.RawPath = ""
		header.Set("Location", public.String())
	}
	return &originResponse{status: resp.StatusCode, header: header, body: data}, nil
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

type renderGroup struct {
	mu    sync.Mutex
	calls map[string]*renderCall
}

// Do makes concurrent misses for one URL render once; every waiter receives
// the same origin result.
func (g *renderGroup) Do(key string, fn func() (*originResponse, error)) (*originResponse, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*renderCall)
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-call.done
		return call.resp, call.err
	}
	call := &renderCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	call.resp, call.err = fn()

	close(call.done)
	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	return call.resp, call.err
}
