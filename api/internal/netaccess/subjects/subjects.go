package subjects

import (
	"context"
	"strings"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/netaccess"
)

// Lookup names the person or token behind a refused request. The API and the
// front door share one, so they share its limits.
type Lookup struct {
	// Now reads the clock; nil uses time.Now. Set it before calling Name.
	Now func() time.Time

	credentials *auth.Store
	stopped     func() bool
	perAddress  *auth.RateLimiter
	all         *auth.RateLimiter
}

// New looks names up in credentials, except while stopped reports true.
// A nil stopped never stops it.
func New(credentials *auth.Store, stopped func() bool) *Lookup {
	s := &Lookup{credentials: credentials, stopped: stopped, perAddress: auth.NewRateLimiter(2, time.Second), all: auth.NewRateLimiter(5, time.Second)}
	clock := func() time.Time {
		if s.Now != nil {
			return s.Now()
		}
		return time.Now()
	}
	s.perAddress.Now, s.all.Now = clock, clock
	return s
}

// Name returns the name behind a valid credential without advancing its use
// times, or "". A bearer header wins over the session cookie, as
// authentication does.
func (s *Lookup) Name(ctx context.Context, address, authorization, cookie string) string {
	bearer, hasBearer := strings.CutPrefix(authorization, "Bearer ")
	if s.credentials == nil || !hasBearer && cookie == "" {
		return ""
	}
	// A restore holds the tables this reads. Waiting for them would take the
	// connections that the server's heartbeat needs.
	if s.stopped != nil && s.stopped() {
		return ""
	}
	// One address gets part of the lookups, so made-up credentials from it
	// don't use up the names of everyone else.
	if allowed, _ := s.perAddress.Allow(netaccess.AttemptAddress(address)); !allowed {
		return ""
	}
	if allowed, _ := s.all.Allow("all"); !allowed {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if hasBearer {
		if strings.HasPrefix(bearer, auth.TokenPrefix) {
			name, err := s.credentials.TokenNamePassive(ctx, bearer)
			if err == nil {
				return name
			}
			return ""
		}
		user, err := s.credentials.ResolveOAuthToken(ctx, bearer)
		if err == nil {
			return user.Name
		}
		return ""
	}
	name, err := s.credentials.SessionUserNamePassive(ctx, cookie)
	if err != nil {
		return ""
	}
	return name
}
