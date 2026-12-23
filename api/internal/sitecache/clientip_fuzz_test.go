package sitecache

import (
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

func FuzzClientIPParsing(f *testing.F) {
	for _, seed := range []string{
		"",
		"203.0.113.7",
		"203.0.113.7, 10.0.0.8",
		"10.0.0.9, 2001:db8::1, 10.0.0.8",
		"bad, 203.0.113.7",
		" 203.0.113.7 ,, 10.0.0.8",
	} {
		f.Add(seed, true)
		f.Add(seed, false)
	}
	trusted, err := parseTrustedProxies([]string{"10.0.0.0/8"})
	if err != nil {
		f.Fatal(err)
	}
	app := fiber.New()
	f.Fuzz(func(t *testing.T, forwarded string, remoteTrusted bool) {
		remote := "192.0.2.10"
		if remoteTrusted {
			remote = "10.0.0.8"
		}
		raw := &fasthttp.RequestCtx{}
		raw.SetRemoteAddr(&net.TCPAddr{IP: net.ParseIP(remote), Port: 443})
		raw.Request.Header.Set(fiber.HeaderXForwardedFor, forwarded)
		c := app.AcquireCtx(raw)
		got := publicAPIClientIP(c, trusted)
		key := clientKey(got)
		app.ReleaseCtx(c)

		if !remoteTrusted && got != remote {
			t.Fatalf("untrusted remote chose forwarded address %q from %q", got, forwarded)
		}
		gotIP := net.ParseIP(got)
		if gotIP == nil {
			t.Fatalf("client IP %q is not an IP address (forwarded %q)", got, forwarded)
		}
		if remoteTrusted && forwarded == "" && got != remote {
			t.Fatalf("empty forwarded header changed remote %q to %q", remote, got)
		}
		if remoteTrusted && got != remote {
			found := false
			for _, part := range strings.Split(forwarded, ",") {
				candidate := net.ParseIP(strings.TrimSpace(part))
				if candidate == nil || !candidate.Equal(gotIP) {
					continue
				}
				found = true
				if trustedProxyIP(candidate, trusted) {
					t.Fatalf("trusted proxy hop %q was selected as client from %q", candidate, forwarded)
				}
			}
			if !found {
				t.Fatalf("client IP %q does not appear in forwarded header %q", got, forwarded)
			}
		}
		fuzzCheckClientKey(t, got, key)
	})
}

func fuzzCheckClientKey(t *testing.T, ip, key string) {
	t.Helper()
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		t.Fatalf("client IP %q does not parse for keying: %v", ip, err)
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		if key != addr.String() {
			t.Fatalf("clientKey(%q) = %q, want %q", ip, key, addr.String())
		}
		return
	}
	prefix, err := netip.ParsePrefix(key)
	if err != nil || prefix.Bits() != 64 || !prefix.Contains(addr) || prefix != prefix.Masked() {
		t.Fatalf("clientKey(%q) = %q, want the client's masked /64", ip, key)
	}
}
