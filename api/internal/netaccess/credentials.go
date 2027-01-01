package netaccess

import (
	"context"
	"strings"

	"gocms/api/internal/auth"
)

// CredentialSubject names a valid credential without advancing its use times.
// A bearer header wins over the session cookie, as authentication does.
func CredentialSubject(ctx context.Context, credentials *auth.Store, authorization, cookie string) string {
	bearer, hasBearer := strings.CutPrefix(authorization, "Bearer ")
	if !hasBearer && cookie == "" {
		return ""
	}
	if hasBearer {
		if strings.HasPrefix(bearer, auth.TokenPrefix) {
			name, err := credentials.TokenNamePassive(ctx, bearer)
			if err == nil {
				return name
			}
			return ""
		}
		user, err := credentials.ResolveOAuthToken(ctx, bearer)
		if err == nil {
			return user.Name
		}
		return ""
	}
	name, err := credentials.SessionUserNamePassive(ctx, cookie)
	if err != nil {
		return ""
	}
	return name
}
