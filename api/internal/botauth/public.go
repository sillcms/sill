package botauth

import (
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// PublicHTTPClient returns a client that refuses to dial non-public addresses
// and does not follow redirects, for requests to URLs an operator typed in.
func PublicHTTPClient(timeout time.Duration) *http.Client {
	return publicDirectoryClient(timeout)
}

// PublicHost checks what can be known without DNS. A name that resolves to a
// non-public address is refused by the client when it dials.
func PublicHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return IsPublicAddr(ip)
	}
	return host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") && !numericIPv4Form(host)
}

// numericIPv4Form reports whether host is made only of decimal or 0x labels,
// such as 2130706433, 0x7f.1, 127.1 or 0177.0.0.1. Resolvers read these as
// IPv4 addresses, while netip accepts only the canonical dotted form.
func numericIPv4Form(host string) bool {
	for label := range strings.SplitSeq(host, ".") {
		digits, hex := label, "0123456789"
		if rest, ok := strings.CutPrefix(label, "0x"); ok {
			digits, hex = rest, "0123456789abcdef"
		}
		if strings.Trim(digits, hex) != "" {
			return false
		}
	}
	return true
}
