// Package publicapi owns the public content route and query contract shared by
// the API handlers and the front door's cache keys.
package publicapi

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/slug"
)

const Prefix = "/api/public/v1"

const (
	QueryLang         = "lang"
	QueryType         = "type"
	QueryLimit        = "limit"
	QueryCursor       = "cursor"
	QueryPage         = "page"
	QueryCounts       = "counts"
	QueryResolveMedia = "resolve_media"
	QueryQ            = "q"
	QueryTaxonomy     = "taxonomy"
	QueryOffset       = "offset"
)

type Route struct {
	Path  string
	Query []string
	// DefaultLimit and MaxLimit bound QueryLimit on a route that reads it.
	DefaultLimit, MaxLimit int
}

const (
	listDefaultLimit = 50
	listMaxLimit     = 100
)

// MaxPagedEntries is how far into a list a numbered page may reach: PostgreSQL
// steps over every entry before the page. readPage in web/src/lib/cms.ts holds
// the same number.
const MaxPagedEntries = 100_000

var (
	LanguagesRoute    = Route{Path: "/languages"}
	RedirectsRoute    = Route{Path: "/redirects"}
	SettingsRoute     = Route{Path: "/settings"}
	ContentModelRoute = Route{Path: "/content-model"}
	EntriesRoute      = Route{Path: "/entries", Query: []string{QueryLang, QueryType, QueryLimit, QueryCursor, QueryPage, QueryCounts, QueryResolveMedia}, DefaultLimit: listDefaultLimit, MaxLimit: listMaxLimit}
	SearchRoute       = Route{Path: "/search", Query: []string{QueryLang, QueryLimit, QueryQ}, DefaultLimit: 20, MaxLimit: 50}
	EntryRoute        = Route{Path: "/entries/:type/:lang/:slug"}
	CommentsRoute     = Route{Path: "/comments/:entry"}
	TermsRoute        = Route{Path: "/terms", Query: []string{QueryLang, QueryTaxonomy, QueryLimit, QueryCursor, QueryOffset}, DefaultLimit: listDefaultLimit, MaxLimit: listMaxLimit}
	TermEntriesRoute  = Route{Path: "/terms/:taxonomy/:lang/:slug/entries", Query: []string{QueryLimit, QueryCursor, QueryPage}, DefaultLimit: listDefaultLimit, MaxLimit: listMaxLimit}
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
	CommentsRoute,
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
	CommentsRoute,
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

// CanonicalPath returns the one path for every spelling of the slug in path,
// which r matched. A slug the API refuses is kept as it is.
func (r Route) CanonicalPath(path string) string {
	rest, ok := strings.CutPrefix(path, Prefix)
	if !ok {
		return path
	}
	parts := strings.Split(rest, "/")
	for i, part := range strings.Split(r.Path, "/") {
		if part != ":slug" || i >= len(parts) {
			continue
		}
		decoded, err := url.PathUnescape(parts[i])
		if err != nil {
			continue
		}
		if canonical, err := slug.Canonical(decoded); err == nil {
			parts[i] = slug.Encode(canonical)
		}
	}
	return Prefix + strings.Join(parts, "/")
}

// CanonicalQuery returns the one query string for every request that r answers
// the same way: only the parameters r reads, in one order, with the limit that
// applies and without empty values. A value r refuses is kept as it is.
func (r Route) CanonicalQuery(peek func(string) (string, bool)) string {
	values := make(map[string]string, len(r.Query))
	for _, name := range r.Query {
		value, ok := peek(name)
		switch {
		case name == QueryLimit:
			if limit, valid := r.Limit(value); valid {
				value = strconv.Itoa(limit)
			}
			values[name] = value
		case name == QueryOffset && ok:
			// Refused whenever it is present.
			values[name] = value
		case value == "" || name == QueryResolveMedia && value == "false" || name == QueryCounts && value == "true":
		case name == QueryPage:
			if page, err := strconv.Atoi(value); err == nil {
				value = strconv.Itoa(page)
			}
			// The first page is the list without a page. Next to a cursor any page
			// is refused.
			if value != "1" || values[QueryCursor] != "" {
				values[name] = value
			}
		default:
			values[name] = value
		}
	}
	return r.EncodeQuery(values)
}

// Limit returns the number of items a limit parameter asks r for: the default
// when raw is empty, and at most MaxLimit. It is false when raw is not a
// positive integer.
func (r Route) Limit(raw string) (int, bool) {
	if raw == "" {
		return r.DefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 {
		return 0, false
	}
	return min(limit, r.MaxLimit), true
}

// PageOffset returns how many entries come before a numbered page of limit
// entries, 0 when raw is empty. It is false when raw is not a positive integer
// or the page ends past MaxPagedEntries.
func PageOffset(raw string, limit int) (int, bool) {
	if raw == "" {
		return 0, true
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 || page > MaxPagedEntries/limit {
		return 0, false
	}
	return (page - 1) * limit, true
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
