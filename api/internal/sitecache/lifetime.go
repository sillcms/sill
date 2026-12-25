package sitecache

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/cachelifetime"
)

// rendererBuildHeader names the renderer's build on everything it renders; it
// never reaches the visitor. web/src/lib/renderer-build.ts makes it.
const rendererBuildHeader = "X-Sill-Build"

// browserAPIAge caps how long a browser keeps a public API answer, because no
// purge reaches a browser.
const browserAPIAge = time.Minute

// behavior reads the settings snapshot. Without one, or when it cannot be read,
// ok is false.
func (d *frontDoor) behavior(c fiber.Ctx) (b SiteBehavior, ok bool) {
	if d.siteBehavior == nil {
		return SiteBehavior{}, false
	}
	b, err := d.siteBehavior(requestContext(c))
	return b, err == nil
}

// responseKind sorts a cached response into its kind. key is its cache key, or
// for a response being written its path.
func (d *frontDoor) responseKind(c fiber.Ctx, key string, entry Entry) cachelifetime.Kind {
	path, _, _ := strings.Cut(key, "?")
	contentType := http.Header(entry.Header).Get(fiber.HeaderContentType)
	switch {
	case path == publicAPISearchPath, isSearchPageKey(key):
		return cachelifetime.Search
	case strings.HasPrefix(path, publicAPIPrefix+"/"):
		return cachelifetime.PublicAPI
	case !slices.Contains(entry.Tags, "site"):
		return cachelifetime.Unpurgeable
	case entry.Status != 0:
		return cachelifetime.Redirects
	case path == "/robots.txt":
		return cachelifetime.Robots
	case isHTML(contentType) && d.isLanguageRoot(c, path):
		return cachelifetime.Home
	case slices.ContainsFunc(entry.Tags, isEntryTag):
		return cachelifetime.Entries
	case isRSS(contentType):
		return cachelifetime.Feeds
	case isHTML(contentType):
		return cachelifetime.Archives
	}
	return cachelifetime.Sitemaps
}

func (d *frontDoor) isLanguageRoot(c fiber.Ctx, path string) bool {
	if path == "/" {
		return true
	}
	b, _ := d.behavior(c)
	return slices.Contains(b.LanguageRoots, path)
}

// lifetimes returns how long a response of kind stays fresh in this door's own
// cache, which every publish purges, and in a CDN in front. A CDN gets the same
// time only while publishes purge it by tag: a purge by URL cannot list every
// address, such as one of a deleted entry.
func (d *frontDoor) lifetimes(c fiber.Ctx, kind cachelifetime.Kind) (own, cdn cachelifetime.Lifetime) {
	b, ok := d.behavior(c)
	own = cachelifetime.For(kind, b.CacheLifetimes, d.pageTTL)
	if d.cdnTagHeader != "" && !d.cdnPurgesByURL && !b.CDNPurgeOff && (ok || d.siteBehavior == nil) {
		return own, own
	}
	return own, own.ForUnpurgedCDN(d.pageTTL)
}

// setCacheControl tells shared caches how long a response of kind stays fresh.
func (d *frontDoor) setCacheControl(c fiber.Ctx, kind cachelifetime.Kind, staleIfError time.Duration) {
	_, cdn := d.lifetimes(c, kind)
	c.Set(fiber.HeaderCacheControl, cacheControlValue(kind, cdn, staleIfError))
}

func cacheControlValue(kind cachelifetime.Kind, l cachelifetime.Lifetime, staleIfError time.Duration) string {
	if l.Fresh < time.Second {
		return revalidateCacheControl
	}
	value := "public"
	add := func(directive string, d time.Duration) {
		value += fmt.Sprintf(", %s=%d", directive, int64(d/time.Second))
	}
	if kind == cachelifetime.PublicAPI {
		add("max-age", min(l.Fresh, browserAPIAge))
	}
	if kind != cachelifetime.PublicAPI || l.Fresh > browserAPIAge {
		add("s-maxage", l.Fresh)
	}
	if l.Stale >= time.Second {
		add("stale-while-revalidate", l.Stale)
	}
	if staleIfError > 0 {
		add("stale-if-error", staleIfError)
	}
	return value
}

// seenBuild is a renderer build and the number of the request it answered.
type seenBuild struct {
	name  string
	asked uint64
}

// sawBuild makes build the current one, unless a later request was answered
// already: in a deployment the old renderer can finish after the new one began.
func (d *frontDoor) sawBuild(build seenBuild) {
	for {
		current := d.rendererBuild.Load()
		if current != nil && current.asked > build.asked {
			return
		}
		if d.rendererBuild.CompareAndSwap(current, &build) {
			return
		}
	}
}

// fresh reports whether entry may be served without asking the renderer. A page
// of another renderer build is not fresh: the scripts and styles it links to
// went away with that build, and the theme may have changed.
func (d *frontDoor) fresh(entry Entry) bool {
	if entry.Purged || !d.now().Before(entry.ExpiresAt) {
		return false
	}
	build := d.rendererBuild.Load()
	return build == nil || entry.Build == "" || entry.Build == build.name
}
