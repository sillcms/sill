package sitecache

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/apidiscovery"
	"gocms/api/openapi"
)

const (
	apiCatalogPath           = "/.well-known/api-catalog"
	openAPIDiscoveryPath     = "/openapi.json"
	apiCatalogLink           = `</.well-known/api-catalog>; rel="api-catalog"`
	apiDiscoveryCacheControl = "public, max-age=300"
	apiCatalogContentType    = `application/linkset+json; profile="https://www.rfc-editor.org/info/rfc9727"`
)

func (d *frontDoor) apiDiscoveryEnabled() bool {
	return d.static == nil && !d.publicAPIOff
}

func (d *frontDoor) serveAPICatalog(c fiber.Ctx) error {
	if c.Method() != http.MethodGet && c.Method() != http.MethodHead {
		c.Set(fiber.HeaderAllow, "GET, HEAD")
		return c.SendStatus(fiber.StatusMethodNotAllowed)
	}
	c.Set(fiber.HeaderCacheControl, apiDiscoveryCacheControl)
	c.Set(fiber.HeaderLink, apiCatalogLink)
	c.Set(fiber.HeaderContentType, apiCatalogContentType)
	if c.Method() == http.MethodHead {
		return c.Send(nil)
	}
	return c.Send(apidiscovery.Catalog)
}

func (d *frontDoor) serveOpenAPI(c fiber.Ctx) error {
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
