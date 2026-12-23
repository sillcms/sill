// Package publicapi owns the public content route and query contract shared by
// the API handlers and the front door's cache keys.
package publicapi

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const Prefix = "/api/public/v1"

const (
	QueryLang         = "lang"
	QueryType         = "type"
	QueryLimit        = "limit"
	QueryCursor       = "cursor"
	QueryResolveMedia = "resolve_media"
	QueryQ            = "q"
	QueryTaxonomy     = "taxonomy"
	QueryOffset       = "offset"
)

type Route struct {
	Path  string
	Query []string
}

var (
	LanguagesRoute    = Route{Path: "/languages"}
	RedirectsRoute    = Route{Path: "/redirects"}
	SettingsRoute     = Route{Path: "/settings"}
	ContentModelRoute = Route{Path: "/content-model"}
	EntriesRoute      = Route{Path: "/entries", Query: []string{QueryLang, QueryType, QueryLimit, QueryCursor, QueryResolveMedia}}
	SearchRoute       = Route{Path: "/search", Query: []string{QueryLang, QueryLimit, QueryQ}}
	EntryRoute        = Route{Path: "/entries/:type/:lang/:slug"}
	TermsRoute        = Route{Path: "/terms", Query: []string{QueryLang, QueryTaxonomy, QueryLimit, QueryCursor, QueryOffset}}
	TermEntriesRoute  = Route{Path: "/terms/:taxonomy/:lang/:slug/entries", Query: []string{QueryLimit, QueryCursor}}
	TermRoute         = Route{Path: "/terms/:taxonomy/:lang/:slug"}
	MenuRoute         = Route{Path: "/menus/:location/:lang"}
	GlobalsRoute      = Route{Path: "/globals/:lang"}
	OpenAPIRoute      = Route{Path: "/openapi.json"}
)

var allRoutes = []Route{
	LanguagesRoute,
	RedirectsRoute,
	SettingsRoute,
	ContentModelRoute,
	EntriesRoute,
	SearchRoute,
	EntryRoute,
	TermsRoute,
	TermEntriesRoute,
	TermRoute,
	MenuRoute,
	GlobalsRoute,
	OpenAPIRoute,
}

var frontDoorRoutes = []Route{
	LanguagesRoute,
	SettingsRoute,
	ContentModelRoute,
	EntriesRoute,
	SearchRoute,
	EntryRoute,
	TermsRoute,
	TermEntriesRoute,
	TermRoute,
	MenuRoute,
	OpenAPIRoute,
}

func FrontDoorRoute(path string) (Route, bool) {
	return matchPrefixed(path, frontDoorRoutes)
}

func matchPrefixed(path string, routes []Route) (Route, bool) {
	rest, ok := strings.CutPrefix(path, Prefix)
	if !ok {
		return Route{}, false
	}
	for _, route := range routes {
		if matchRoute(route.Path, rest) {
			return route, true
		}
	}
	return Route{}, false
}

func matchRoute(pattern, path string) bool {
	patternParts := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	pathParts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(patternParts) != len(pathParts) {
		return false
	}
	for i, part := range patternParts {
		if strings.HasPrefix(part, ":") {
			if pathParts[i] == "" {
				return false
			}
			continue
		}
		if part != pathParts[i] {
			return false
		}
	}
	return true
}

func (r Route) CanonicalQuery(peek func(string) (string, bool)) string {
	values := make(map[string]string, len(r.Query))
	for _, name := range r.Query {
		if value, ok := peek(name); ok {
			values[name] = value
		}
	}
	return r.EncodeQuery(values)
}

func (r Route) EncodeQuery(values map[string]string) string {
	var out strings.Builder
	for _, name := range r.Query {
		value, ok := values[name]
		if !ok {
			continue
		}
		if out.Len() != 0 {
			out.WriteByte('&')
		}
		out.WriteString(url.QueryEscape(name))
		out.WriteByte('=')
		out.WriteString(url.QueryEscape(value))
	}
	return out.String()
}

func Query(c fiber.Ctx, name string) string {
	mustHaveQuery(c.FullPath(), name)
	return c.Query(name)
}

func HasQuery(c fiber.Ctx, name string) bool {
	mustHaveQuery(c.FullPath(), name)
	return c.Request().URI().QueryArgs().Has(name)
}

func mustHaveQuery(path, name string) {
	route, ok := matchPrefixed(path, allRoutes)
	if !ok || !slices.Contains(route.Query, name) {
		panic(fmt.Sprintf("publicapi: %s reads query parameter %q outside the shared cache contract", path, name))
	}
}
