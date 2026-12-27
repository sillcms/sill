// Package mcpserver exposes the CMS's admin content operations over MCP.
package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/audit"
	cmsauth "gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
)

const (
	implementationName    = "gocms"
	implementationVersion = "v1"
)

type Deps struct {
	Auth      *cmsauth.Store
	Audit     *audit.Store
	Store     *content.Store
	Redirects *redirects.Store
	Media     *media.Store
	Menus     *menus.Store
	Terms     *terms.Store
	// Search backs search_entries. Nil uses Store's keyword search.
	Search content.Searcher
	// MaxBodyBytes matches the admin API's body limit, so a request it accepts is accepted here too.
	MaxBodyBytes int64
	// Writes counts the calls of each user, by id, to tools that write. Nil sets
	// no limit.
	Writes *cmsauth.RateLimiter
}

// taxonomyKeys falls back to the compiled model, because the discovery files
// describe the tools without stores.
func (d Deps) taxonomyKeys() []string {
	if d.Terms == nil {
		return content.DeclaredModel().TaxonomyKeys()
	}
	return d.Terms.TaxonomyKeys()
}

// NewHandler returns the authenticated Streamable HTTP handler mounted at /mcp.
func NewHandler(d Deps) http.Handler {
	server := newServer(d)
	streamable := refuseSubscriptionsListen(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: d.MaxBodyBytes}))

	verifier := func(ctx context.Context, plaintext string, _ *http.Request) (*auth.TokenInfo, error) {
		u, tok, err := d.Auth.ResolveToken(ctx, plaintext)
		if errors.Is(err, cmsauth.ErrInvalidToken) {
			return nil, auth.ErrInvalidToken
		}
		if err != nil {
			slog.ErrorContext(ctx, "resolve MCP token", "err", err)
			return nil, errors.New("internal error")
		}
		var expiration time.Time
		if tok.ExpiresAt != nil {
			expiration = *tok.ExpiresAt
		}
		return &auth.TokenInfo{
			UserID:     u.ID.String(),
			Expiration: expiration,
			Extra:      map[string]any{"user": u},
		}, nil
	}
	return auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(oneCall(streamable))
}

// refuseSubscriptionsListen answers before the transport opens the stream the
// protocol requires for a listen call. Protocol version 2026-07-28 requires
// the Mcp-Method header on a valid call, so no request body is read here.
func refuseSubscriptionsListen(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Method") == "subscriptions/listen" {
			http.Error(w, "subscriptions/listen is not supported", http.StatusNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newServer(d Deps) *mcp.Server {
	server, _, _ := newMCPServer(d)
	return server
}

func newMCPServer(d Deps) (*mcp.Server, []toolMetadata, []*mcp.Prompt) {
	server := mcp.NewServer(&mcp.Implementation{Name: implementationName, Version: implementationVersion}, &mcp.ServerOptions{
		Instructions: "Manage Sill content with the caller's admin API capabilities.",
		// Empty tool and prompt capabilities keep their listChanged flags off,
		// which the SDK otherwise infers as true. Logging is deprecated by MCP,
		// but removing it would take a capability away from clients.
		Capabilities: &mcp.ServerCapabilities{
			Logging: &mcp.LoggingCapabilities{}, //nolint:staticcheck // see above
			Tools:   &mcp.ToolCapabilities{},
			Prompts: &mcp.PromptCapabilities{},
		},
	})
	tools := registerTools(server, d)
	return server, tools, registerPrompts(server, tools)
}

func userFromRequest(req *mcp.CallToolRequest) (*cmsauth.User, error) {
	return userFromExtra(req.Extra)
}

func userFromExtra(extra *mcp.RequestExtra) (*cmsauth.User, error) {
	if extra == nil || extra.TokenInfo == nil {
		return nil, errors.New("internal error")
	}
	u, ok := extra.TokenInfo.Extra["user"].(*cmsauth.User)
	if !ok || u == nil {
		return nil, errors.New("internal error")
	}
	return u, nil
}

func requireCapability(req *mcp.CallToolRequest, capability cmsauth.Capability) (*cmsauth.User, error) {
	u, err := userFromRequest(req)
	if err != nil {
		return nil, err
	}
	if !u.Has(capability) {
		return nil, errForbidden
	}
	return u, nil
}
