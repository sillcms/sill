package monitoring

import (
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gocms/api/internal/botauth"
	"gocms/api/internal/logging"
)

var refusedHeaderNames = map[string]bool{
	"host": true, "content-type": true, "content-length": true, "content-encoding": true,
	"transfer-encoding": true, "connection": true, "user-agent": true,
}

func validateLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", ValidationError{Msg: "label is required", Field: "label"}
	}
	if utf8.RuneCountInString(label) > 120 {
		return "", ValidationError{Msg: "label must be at most 120 characters", Field: "label"}
	}
	return label, nil
}

func validateInput(in Input, allowPrivate bool) (Input, error) {
	in, err := ValidateDetails(in, allowPrivate)
	if err != nil {
		return in, err
	}
	if err := ValidateKey(in.Key); err != nil {
		return in, err
	}
	return in, nil
}

// ValidateDetails checks every connection field except the key, which a
// replacement may omit when it keeps the saved one.
func ValidateDetails(in Input, allowPrivate bool) (Input, error) {
	var err error
	in.Label, err = validateLabel(in.Label)
	if err != nil {
		return in, err
	}
	address, err := NormalizeAddress(in.Address, allowPrivate)
	if err != nil {
		return in, err
	}
	in.Address = address
	in.HeaderName = strings.TrimSpace(in.HeaderName)
	if !validHeaderName(in.HeaderName) {
		return in, ValidationError{Msg: "header_name must be a valid HTTP field name", Field: "header_name"}
	}
	if refusedHeaderNames[strings.ToLower(in.HeaderName)] {
		return in, ValidationError{Msg: "header_name must not replace a header HTTP or the exporter sets", Field: "header_name"}
	}
	if utf8.RuneCountInString(in.HeaderName) > 120 {
		return in, ValidationError{Msg: "header_name must be at most 120 characters", Field: "header_name"}
	}
	if !in.Logs && !in.Metrics {
		return in, ValidationError{Msg: "logs or metrics must be on", Field: "logs"}
	}
	return in, nil
}

// ValidateKey checks the header value rules without revealing the key.
func ValidateKey(key logging.Secret) error {
	if key == "" {
		return ValidationError{Msg: "key is required", Field: "key"}
	}
	if utf8.RuneCountInString(string(key)) > 4096 {
		return ValidationError{Msg: "key must be at most 4096 characters", Field: "key"}
	}
	for _, r := range string(key) {
		if unicode.IsControl(r) {
			return ValidationError{Msg: "key must not hold control characters", Field: "key"}
		}
	}
	return nil
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTokenByte(name[i]) {
			return false
		}
	}
	return true
}

func isTokenByte(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

// NormalizeAddress checks the stored service address and removes one trailing
// slash. A host name that later resolves inside is refused again when the
// export client dials.
func NormalizeAddress(raw string, allowPrivate bool) (string, error) {
	invalid := ValidationError{Msg: "address must be an absolute https URL without credentials, a query or a fragment", Field: "address"}
	if utf8.RuneCountInString(raw) > 500 {
		return "", ValidationError{Msg: "address must be at most 500 characters", Field: "address"}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || !u.IsAbs() {
		return "", invalid
	}
	if u.Scheme != "https" && (!allowPrivate || u.Scheme != "http") {
		return "", invalid
	}
	address := strings.TrimSuffix(raw, "/")
	host := u.Hostname()
	if metadataAddress(host) {
		return "", ValidationError{Msg: "address must be the address of a monitoring service, not an internal address of the cloud provider", Field: "address"}
	}
	if !allowPrivate && !botauth.PublicHost(host) {
		return "", ValidationError{Msg: "address must point to a public address", Field: "address"}
	}
	return address, nil
}

// metadataAddresses hand out a cloud server's credentials outside the
// link-local ranges or control it: AWS, EKS Pod Identity, Google Cloud, Alibaba
// Cloud and Azure.
var metadataAddresses = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd00:ec2::23"),
	netip.MustParseAddr("fd20:ce::254"),
	netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("168.63.129.16"),
}

var (
	compatible = netip.MustParsePrefix("::/96")
	translated = netip.MustParsePrefix("::ffff:0:0:0/96")
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	localNAT64 = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour  = netip.MustParsePrefix("2002::/16")
)

// carriedIPv4 returns the IPv4 addresses a gateway may read out of ip. The
// local NAT64 range leaves the place to the network: RFC 6052 puts the address
// around byte 8 for a /48, /56 or /64 and at the end for a /96.
func carriedIPv4(ip netip.Addr) []netip.Addr {
	if !ip.Is6() {
		return nil
	}
	b := ip.As16()
	last := netip.AddrFrom4([4]byte(b[12:16]))
	switch {
	case compatible.Contains(ip), translated.Contains(ip), nat64.Contains(ip):
		return []netip.Addr{last}
	case localNAT64.Contains(ip):
		return []netip.Addr{
			netip.AddrFrom4([4]byte{b[6], b[7], b[9], b[10]}),
			netip.AddrFrom4([4]byte{b[7], b[9], b[10], b[11]}),
			netip.AddrFrom4([4]byte(b[9:13])),
			last,
		}
	case sixToFour.Contains(ip):
		return []netip.Addr{netip.AddrFrom4([4]byte(b[2:6]))}
	}
	return nil
}

// metadataAddress also covers every link-local address: clouds answer on
// several of them, and a collector has no reason to use one.
func metadataAddress(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap().WithZone("")
	return slices.ContainsFunc(append(carriedIPv4(ip), ip), func(ip netip.Addr) bool {
		return ip.IsLinkLocalUnicast() || slices.Contains(metadataAddresses, ip)
	})
}
