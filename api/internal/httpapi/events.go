package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/sitecache"
)

const (
	defaultEventHeartbeat   = 15 * time.Second
	defaultEventMaxLifetime = 90 * time.Second // below the 2-minute WriteTimeout in New
	streamCheckTimeout      = 2 * time.Second
	// maxFailedStreamChecks is how many checks in a row may fail to reach the
	// database before the stream closes, since a revoked session looks the same.
	maxFailedStreamChecks = 2
)

// registerEventStreamRoute mounts GET /api/v1/admin/events before the
// authenticated admin group so its passive session middleware validates and
// rotates session cookies without advancing last_seen_at.
func registerEventStreamRoute(app *fiber.App, d Deps, secureCookie bool) {
	passiveAuth := auth.MiddlewareWithConfig(d.Auth, auth.MiddlewareConfig{
		SecureCookie: secureCookie,
		Passive:      true,
	})
	adminOrigin := ""
	if d.Auth != nil {
		if u, err := url.Parse(d.Auth.AdminURL); err == nil && u.Host != "" {
			adminOrigin = u.Scheme + "://" + u.Host
		}
	}
	app.Get("/api/v1/admin/events", sameOriginEventStream(adminOrigin), passiveAuth, auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		bearer, hasBearer := strings.CutPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ")
		if !acceptsEventStream(c.Get(fiber.HeaderAccept)) {
			return fiber.NewError(fiber.StatusNotAcceptable, "Accept header must include text/event-stream")
		}
		if d.Backups != nil {
			fenced, err := d.Backups.Fenced(c.Context())
			if err != nil {
				return err
			}
			if fenced {
				return refuseForRestore(c)
			}
		}

		u, _ := auth.UserFromContext(c)
		sess, hasSession := auth.SessionFromContext(c)
		var sessionID uuid.UUID
		if hasSession {
			sessionID = sess.ID
		}

		c.Set(fiber.HeaderContentType, "text/event-stream; charset=utf-8")
		c.Set(fiber.HeaderCacheControl, "private, no-store, no-cache")
		c.Set(fiber.HeaderConnection, "keep-alive")
		c.Set("X-Accel-Buffering", "no")

		var userID uuid.UUID
		if u != nil {
			userID = u.ID
		}
		events, filter := d.Events, eventFilter(u)
		authStore := d.Auth
		backupStore := d.Backups
		networkFollower := d.NetworkAccess
		networkOff := d.NetworkAccessOff
		trustedProxies := d.TrustedProxies
		networkAddress := sitecache.ClientIP(c, d.TrustedProxies)
		networkBearer := networkBearerEligible(c)
		networkGateway := d.NetworkGateway
		gatewayPasses := map[string][]string{
			"cloudflare_access": sitecache.GatewayPassValues(c, "cloudflare_access"),
			"google_iap":        sitecache.GatewayPassValues(c, "google_iap"),
		}
		streamContext := context.WithoutCancel(c.Context())
		heartbeatInterval := d.EventHeartbeat
		if heartbeatInterval <= 0 {
			heartbeatInterval = defaultEventHeartbeat
		}
		maxLifetime := d.EventMaxLifetime
		if maxLifetime <= 0 {
			maxLifetime = defaultEventMaxLifetime
		}

		return c.SendStreamWriter(func(w *bufio.Writer) {
			sub := events.Subscribe(userID, filter)
			defer sub.Close()

			if _, err := fmt.Fprint(w, "retry: 2000\n\n"); err != nil {
				return
			}
			if err := writeSSEEvent(w, adminevents.WireEvent{Type: adminevents.TypeConnected}); err != nil {
				return
			}

			heartbeat := time.NewTicker(heartbeatInterval)
			defer heartbeat.Stop()
			lifetime := time.NewTimer(maxLifetime)
			defer lifetime.Stop()
			failedChecks := 0

			for {
				select {
				case ev, ok := <-sub.Events():
					if !ok {
						return
					}
					if err := writeSSEEvent(w, ev); err != nil {
						return
					}
				case <-heartbeat.C:
					if networkFollower != nil && !networkOff {
						rule, ready := networkFollower.Current()
						if !ready {
							return
						}
						decision := sitecache.CheckNetworkAndGateway(streamContext, networkAddress, trustedProxies, networkBearer, rule, networkGateway, gatewayPasses[rule.Gateway.Provider])
						if !decision.Allowed() {
							if decision.Refusal == "gateway" {
								slog.DebugContext(streamContext, "sign-in gateway pass no longer admits the event stream", "event", "netaccess.gateway_stream_closed", "reason", decision.Gateway.Reason)
							}
							return
						}
					}
					freshUser, ok, err := streamStillAuthorized(authStore, backupStore, hasSession, sessionID, hasBearer, bearer)
					if err != nil {
						if failedChecks++; failedChecks >= maxFailedStreamChecks {
							return
						}
					} else {
						failedChecks = 0
						if !ok {
							return
						}
					}
					if freshUser != nil {
						sub.UpdateFilter(eventFilter(freshUser))
					}
					if err := writeSSEEvent(w, adminevents.WireEvent{Type: adminevents.TypeHeartbeat}); err != nil {
						return
					}
				case <-lifetime.C:
					// rotate marks a planned close, which is not a failure.
					_ = writeSSEEvent(w, adminevents.WireEvent{Type: adminevents.TypeRotate})
					return
				}
			}
		})
	})
}

// sameOriginEventStream rejects cookie-authenticated cross-origin requests
// before session lookup, so a rejected request never rotates the cookie.
// Browser EventSource cannot attach X-CMS-CSRF; this check replaces it. Origin
// is the fallback for browsers that send no fetch metadata. It must be the
// request's own origin or adminOrigin: behind a proxy that ends TLS or
// rewrites Host, the request does not show the origin the browser used.
func sameOriginEventStream(adminOrigin string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if strings.HasPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ") {
			return c.Next()
		}
		secFetchSite := strings.ToLower(strings.TrimSpace(c.Get("Sec-Fetch-Site")))
		if secFetchSite != "" && secFetchSite != "same-origin" {
			return fiber.NewError(fiber.StatusForbidden, "cross-origin event stream forbidden")
		}
		if origin := c.Get(fiber.HeaderOrigin); secFetchSite == "" && origin != "" &&
			!sameOrigin(origin, c.Scheme()+"://"+c.Host()) &&
			(adminOrigin == "" || !sameOrigin(origin, adminOrigin)) {
			return fiber.NewError(fiber.StatusForbidden, "cross-origin event stream forbidden")
		}
		return c.Next()
	}
}

// sameOrigin compares two origins as a browser does: one without a port has its
// scheme's default port.
func sameOrigin(a, b string) bool {
	normal := func(origin string) string {
		origin = strings.ToLower(origin)
		if strings.HasPrefix(origin, "https://") {
			return strings.TrimSuffix(origin, ":443")
		}
		return strings.TrimSuffix(origin, ":80")
	}
	return normal(a) == normal(b)
}

func acceptsEventStream(accept string) bool {
	for part := range strings.SplitSeq(accept, ",") {
		mediaType, _, _ := strings.Cut(part, ";")
		if strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream") {
			return true
		}
	}
	return false
}

func writeSSEEvent(w *bufio.Writer, ev adminevents.WireEvent) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal sse event: %w", err)
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, raw); err != nil {
		return err
	}
	return w.Flush()
}

// streamStillAuthorized checks that the stream's session or token still reads
// entries, and returns its current user. An error means the check could not
// run, which says nothing about the session.
func streamStillAuthorized(
	authStore *auth.Store,
	backupStore *backups.Store,
	hasSession bool,
	sessionID uuid.UUID,
	hasBearer bool,
	bearer string,
) (*auth.User, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), streamCheckTimeout)
	defer cancel()

	if backupStore != nil {
		fenced, err := backupStore.Fenced(ctx)
		if err != nil {
			return nil, false, err
		}
		if fenced {
			return nil, false, nil
		}
	}
	if authStore == nil {
		return nil, true, nil
	}
	var u *auth.User
	var err error
	switch {
	case hasSession:
		u, err = authStore.ActiveSessionUser(ctx, sessionID)
	case hasBearer:
		u, _, err = authStore.ResolveToken(ctx, bearer)
		if errors.Is(err, auth.ErrInvalidToken) {
			u, err = authStore.ResolveOAuthToken(ctx, bearer)
		}
	default:
		return nil, false, nil
	}
	if errors.Is(err, auth.ErrInvalidToken) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return u, u.Has(auth.CapEntriesRead), nil
}

func eventFilter(u *auth.User) func(adminevents.Event) bool {
	if u == nil {
		return nil
	}
	copied := *u
	if u.Scopes != nil {
		copied.Scopes = make(map[auth.Capability]bool, len(u.Scopes))
		for k, v := range u.Scopes {
			copied.Scopes[k] = v
		}
	}
	return func(ev adminevents.Event) bool {
		return canReceiveEvent(&copied, ev)
	}
}

func canReceiveEvent(u *auth.User, ev adminevents.Event) bool {
	if u == nil || !u.Has(auth.CapEntriesRead) {
		return false
	}
	switch ev.Type {
	case adminevents.TypeNotification:
		return ev.UserID != nil && *ev.UserID == u.ID && u.Has(auth.CapPreferencesManageOwn)
	case adminevents.TypeEntryChanged, adminevents.TypeReviewChanged:
		return auth.CanAccessEntry(u, ev.AuthorID)
	case adminevents.TypeJobChanged:
		switch ev.Kind {
		case adminevents.JobDeploy:
			return mayReadRuns(u)
		case adminevents.JobImport:
			return u.Has(auth.CapImportsManage)
		case adminevents.JobExport:
			return u.Has(auth.CapExportsManage)
		case adminevents.JobBackup:
			return u.Has(auth.CapBackupsManage)
		default:
			return false
		}
	default:
		return false
	}
}
