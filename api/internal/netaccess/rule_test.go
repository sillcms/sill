package netaccess_test

import (
	"fmt"
	"net/netip"
	"strings"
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

func TestValidate(t *testing.T) {
	for _, tt := range []struct {
		name, address, use, want string
		trusted                  []netip.Prefix
	}{
		{"office", "192.0.2.129/24", "all", "192.0.2.0/24", nil},
		{"office", "192.0.2.1", "all", "192.0.2.1/32", nil},
		{"office", "2001:db8::1", "tokens", "2001:db8::1/128", nil},
		{"office", "::ffff:192.0.2.1/120", "all", "192.0.2.0/24", nil},
		{"office", "::ffff:192.0.2.1", "all", "192.0.2.1/32", nil},
		{"office", "10.0.0.0/8", "all", "10.0.0.0/8", nil},
		{"office", "2001::/16", "all", "2001::/16", nil},
		{"office", "10.0.0.0/7", "all", "", nil},
		{"office", "2001::/15", "all", "", nil},
		{"office", "fe80::1%eth0", "all", "", nil},
		{"office", "bad", "all", "", nil},
		{"", "192.0.2.1", "all", "", nil},
		{"line\nfeed", "192.0.2.1", "all", "", nil},
		{strings.Repeat("x", 81), "192.0.2.1", "all", "", nil},
		{"office", "192.0.2.1", "unknown", "", nil},
		{"office", "192.0.2.1", "all", "", []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}},
		{"office", "192.0.2.0/24", "all", "", []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}},
	} {
		t.Run(fmt.Sprintf("%s/%s/%s", tt.name, tt.address, tt.use), func(t *testing.T) {
			got, err := netaccess.Validate("on", []netaccess.NetworkInput{{ID: "office", Name: tt.name, Range: tt.address, Use: tt.use}}, tt.trusted)
			if tt.want == "" {
				if err == nil {
					t.Fatal("Validate accepted invalid network")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Networks[0].Range.String() != tt.want {
				t.Fatalf("range = %s, want %s", got.Networks[0].Range, tt.want)
			}
		})
	}
	inputs := []netaccess.NetworkInput{{ID: "one", Name: "one", Range: "192.0.2.1/24", Use: "all"}, {ID: "two", Name: "two", Range: "192.0.2.2/24", Use: "tokens"}}
	if _, err := netaccess.Validate("on", inputs, nil); err == nil {
		t.Fatal("accepted duplicate masked range")
	}
	inputs[1].Range = "198.51.100.0/24"
	inputs[1].ID = "one"
	if _, err := netaccess.Validate("on", inputs, nil); err == nil {
		t.Fatal("accepted duplicate id")
	}
	if _, err := netaccess.Validate("unknown", nil, nil); err == nil {
		t.Fatal("accepted unknown mode")
	}
	inputs = nil
	for i := range 101 {
		inputs = append(inputs, netaccess.NetworkInput{ID: fmt.Sprint(i), Name: "office", Range: fmt.Sprintf("10.0.0.%d", i), Use: "all"})
	}
	if _, err := netaccess.Validate("on", inputs, nil); err == nil {
		t.Fatal("accepted 101 networks")
	}
}
