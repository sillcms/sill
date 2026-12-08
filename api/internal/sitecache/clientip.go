package sitecache

import (
	"net"

	"github.com/gofiber/fiber/v3"
)

// ClientIP is the front door's client address rule, for other apps that rate
// limit by client: X-Forwarded-For counts only when the request came from a
// trusted proxy, and the rightmost untrusted hop wins.
func ClientIP(c fiber.Ctx, trusted []*net.IPNet) string { return publicAPIClientIP(c, trusted) }

// ParseTrustedProxies parses TRUSTED_PROXIES CIDRs for ClientIP.
func ParseTrustedProxies(values []string) ([]*net.IPNet, error) { return parseTrustedProxies(values) }
