package sitecache

import (
	"net"
	"net/netip"

	"github.com/gofiber/fiber/v3"
	"gocms/api/internal/netaccess"
)

// ClientKey is the front door's rate-limit key for a client, for other apps
// that rate limit by client. The address follows the front door's rule:
// X-Forwarded-For counts only when the request came from a trusted proxy, and
// the rightmost untrusted hop wins. An IPv6 client usually holds a whole /64
// and can pick a fresh address per request, so the key is that /64.
func ClientKey(c fiber.Ctx, trusted []*net.IPNet) string {
	return clientKey(publicAPIClientIP(c, trusted))
}

// ClientIP is the client address behind the trusted proxies, without the
// rate-limiting IPv6 /64 folding.
func ClientIP(c fiber.Ctx, trusted []*net.IPNet) string {
	return publicAPIClientIP(c, trusted)
}

func clientKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

// ParseTrustedProxies parses TRUSTED_PROXIES CIDRs for ClientKey.
func ParseTrustedProxies(values []string) ([]*net.IPNet, error) { return parseTrustedProxies(values) }

// CheckNetwork applies rule to address, the ClientIP of a request. A trusted
// proxy's own address is never allowed: it stands for a caller whose address
// the proxy didn't pass on.
func CheckNetwork(address string, trusted []*net.IPNet, bearer bool, rule netaccess.Rule) netaccess.Decision {
	if ip := net.ParseIP(address); ip == nil || trustedProxyIP(ip, trusted) {
		return netaccess.Decision{}
	}
	return netaccess.Check(address, bearer, rule)
}
