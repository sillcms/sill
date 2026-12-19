package sitecache

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"

	"gocms/api/internal/apidiscovery"
	"gocms/api/openapi"
)

const (
	apiCatalogPath           = "/.well-known/api-catalog"
	agentSearchPath          = "/.well-known/search"
	openAPIDiscoveryPath     = "/openapi.json"
	apiCatalogLink           = `</.well-known/api-catalog>; rel="api-catalog"`
	apiDiscoveryCacheControl = "public, max-age=300"
	apiCatalogContentType    = `application/linkset+json; profile="https://www.rfc-editor.org/info/rfc9727"`
)

// apiDiscoveryEnabled is decided per request, because a static build has no
// public API and the render mode can change while the server runs.
func (d *frontDoor) apiDiscoveryEnabled(c fiber.Ctx) bool {
	return !d.publicAPIOff && !d.staticMode(c)
}

// byAPIDiscovery serves the handler built for this request's discovery state.
func (d *frontDoor) byAPIDiscovery(build func(apiDiscovery bool) http.Handler) fiber.Handler {
	on, off := adaptor.HTTPHandler(build(true)), adaptor.HTTPHandler(build(false))
	return func(c fiber.Ctx) error {
		if d.apiDiscoveryEnabled(c) {
			return on(c)
		}
		return off(c)
	}
}

func (d *frontDoor) serveAPICatalog(c fiber.Ctx) error {
	if !d.apiDiscoveryEnabled(c) {
		return d.staticOff(c)
	}
	if c.Method() != http.MethodGet && c.Method() != http.MethodHead {
		c.Set(fiber.HeaderAllow, "GET, HEAD")
		return c.SendStatus(fiber.StatusMethodNotAllowed)
	}
	// The catalog follows the search_for_agents switch, so a shared cache must
	// not keep an answer from before a settings save.
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderLink, apiCatalogLink)
	c.Set(fiber.HeaderContentType, apiCatalogContentType)
	if c.Method() == http.MethodHead {
		return c.Send(nil)
	}
	if d.searchForAgents(c) {
		return c.Send(apidiscovery.CatalogWithSearch)
	}
	return c.Send(apidiscovery.Catalog)
}

// searchForAgents reads the stored switch from the settings snapshot the purge
// listener keeps in memory, so a settings save takes effect without a query
// per request.
func (d *frontDoor) searchForAgents(c fiber.Ctx) bool {
	if d.siteBehavior == nil {
		return false
	}
	b, err := d.siteBehavior(requestContext(c))
	return err == nil && b.SearchForAgents
}

// serveAgentSearch answers /.well-known/search as the public search: same
// published-only results, cache key, cache headers and per-client budgets.
func (d *frontDoor) serveAgentSearch(c fiber.Ctx) error {
	if !d.searchForAgents(c) {
		// A cache in front must not keep this 404 once the switch turns on.
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.SendStatus(fiber.StatusNotFound)
	}
	c.Path(publicAPISearchPath)
	return d.handlePublicAPI(c)
}

func (d *frontDoor) serveOpenAPI(c fiber.Ctx) error {
	if !d.apiDiscoveryEnabled(c) {
		return d.staticOff(c)
	}
	if c.Method() != http.MethodGet && c.Method() != http.MethodHead {
		c.Set(fiber.HeaderAllow, "GET, HEAD")
		return c.SendStatus(fiber.StatusMethodNotAllowed)
	}
	c.Set(fiber.HeaderCacheControl, apiDiscoveryCacheControl)
	c.Set(fiber.HeaderContentType, "application/json; charset=utf-8")
	if c.Method() == http.MethodHead {
		return c.Send(nil)
	}
	return c.Send(openapi.Public)
}

func addAPICatalogLink(c fiber.Ctx) {
	link := apiCatalogLink
	for _, existing := range c.GetRespHeaders()["Link"] {
		if existing == link || strings.Contains(existing, `rel="api-catalog"`) {
			return
		}
	}
	c.Add(fiber.HeaderLink, link)
}
