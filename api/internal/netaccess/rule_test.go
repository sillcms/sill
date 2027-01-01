package netaccess_test

import (
	"net/netip"
	"testing"

	"gocms/api/internal/netaccess"
)

func TestCheck(t *testing.T) {
	rule := netaccess.Rule{Mode: "on", Networks: []netaccess.Network{
		{ID: "office", Range: netip.MustParsePrefix("192.0.2.0/24"), Use: "all"},
		{ID: "automation", Range: netip.MustParsePrefix("2001:db8::/32"), Use: "tokens"},
	}}
	for _, tt := range []struct {
		address string
		bearer  bool
		allowed bool
		network string
	}{
		{"192.0.2.0", false, true, "office"},
		{"192.0.2.255", false, true, "office"},
		{"192.0.3.0", true, false, ""},
		{"::ffff:192.0.2.10", false, true, "office"},
		{"2001:db8::", true, true, "automation"},
		{"2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", true, true, "automation"},
		{"2001:db9::", true, false, ""},
		{"2001:db8::1", false, false, ""},
		{"2001:db8::1%eth0", true, false, ""},
		{"garbage", true, false, ""},
		{"", false, false, ""},
	} {
		t.Run(tt.address, func(t *testing.T) {
			got := netaccess.Check(tt.address, tt.bearer, rule)
			if got.Allowed != tt.allowed || got.NetworkID != tt.network {
				t.Fatalf("Check(%q, %v) = %+v, want allowed %v, network %q", tt.address, tt.bearer, got, tt.allowed, tt.network)
			}
		})
	}
}
