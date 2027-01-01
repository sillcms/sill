package netaccess_test

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"gocms/api/internal/netaccess"
)

func TestParseRuleReadsJSONAndYAML(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	wantNetworks := []struct {
		id, name, networkRange, use string
	}{
		{"203.0.113.0/28/all", "Office VPN", "203.0.113.0/28", "all"},
		{"2001:db8:42::/48/all", "Office VPN, IPv6", "2001:db8:42::/48", "all"},
		{"198.51.100.4/32/tokens", "Build server", "198.51.100.4/32", "tokens"},
	}
	for _, tt := range []struct {
		name, document string
	}{
		{"terraform JSON", read("terraform.json")},
		{"terraform YAML", read("terraform.yaml")},
		{"handwritten YAML", "version: 1\nmode: on\nnetworks:\n  - name: Office VPN\n    range: 203.0.113.0/28\n  - name: Office VPN, IPv6\n    range: 2001:db8:42::/48\n  - name: Build server\n    range: 198.51.100.4\n    use: tokens\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule, err := netaccess.ParseRule([]byte(tt.document), nil)
			if err != nil {
				t.Fatal(err)
			}
			if rule.Mode != "on" || len(rule.Networks) != len(wantNetworks) {
				t.Fatalf("rule = %+v, want on with %d networks", rule, len(wantNetworks))
			}
			for i, want := range wantNetworks {
				got := rule.Networks[i]
				if got.ID != want.id || got.Name != want.name || got.Range.String() != want.networkRange || got.Use != want.use {
					t.Errorf("network %d = %+v, want id %q name %q range %q use %q", i, got, want.id, want.name, want.networkRange, want.use)
				}
			}
		})
	}
	for _, tt := range []struct {
		name, mode, want string
	}{
		{"unquoted on", "on", "on"},
		{"quoted on", `"on"`, "on"},
		{"unquoted off", "off", "off"},
		{"quoted off", `"off"`, "off"},
		{"unquoted watch", "watch", "watch"},
		{"quoted watch", `"watch"`, "watch"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule, err := netaccess.ParseRule([]byte("version: 1\nmode: "+tt.mode+"\n"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if rule.Mode != tt.want {
				t.Fatalf("mode = %q, want %q", rule.Mode, tt.want)
			}
		})
	}
	t.Run("CRLF line ends", func(t *testing.T) {
		rule, err := netaccess.ParseRule([]byte("version: 1\r\nmode: on\r\nnetworks:\r\n  - name: Office\r\n    range: 203.0.113.0/28\r\n"), nil)
		if err != nil || len(rule.Networks) != 1 || rule.Networks[0].Name != "Office" {
			t.Fatalf("rule = %+v, error %v, want the Office network", rule, err)
		}
	})
	t.Run("JSON Unicode escape", func(t *testing.T) {
		rule, err := netaccess.ParseRule([]byte(`{"version":1,"mode":"on","networks":[{"name":"\u003cOffice\u003e","range":"203.0.113.0/28"}]}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := rule.Networks[0].Name; got != "<Office>" {
			t.Fatalf("name = %q, want <Office>", got)
		}
	})
	t.Run("JSON with escaped slashes", func(t *testing.T) {
		rule, err := netaccess.ParseRule([]byte(`{"version":1,"mode":"on","networks":[{"name":"A\/B \\/","range":"203.0.113.0\/28"}]}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := rule.Networks[0]; got.Name != `A/B \/` || got.Range.String() != "203.0.113.0/28" {
			t.Fatalf("network = %+v, want the slashes without their escapes", got)
		}
	})
	t.Run("JSON escapes for characters outside the basic plane", func(t *testing.T) {
		document := "{\n\t\"version\": 1,\n\t\"mode\": \"on\",\n\t\"networks\": [{\"name\": \"Office \\uD83D\\uDE80 \\\\uD83D\\\\uDE80\", \"range\": \"203.0.113.0/28\"}]\n}"
		rule, err := netaccess.ParseRule([]byte(document), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := rule.Networks[0].Name, "Office \U0001F680 \\uD83D\\uDE80"; got != want {
			t.Fatalf("name = %q, want %q", got, want)
		}
	})
}

func utf16Text(text string) string {
	out := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return string(out)
}

func TestParseRuleRefusals(t *testing.T) {
	base := "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n"
	large := append([]byte("version: 1\nmode: on\n# "), bytes.Repeat([]byte("x"), netaccess.MaxDocumentBytes)...)
	crowded := "version: 1\nmode: on\nnetworks:\n"
	for i := range 101 {
		crowded += fmt.Sprintf("  - name: Office %d\n    range: 10.0.0.%d\n", i, i)
	}
	for _, tt := range []struct {
		name, document, want string
		trusted              []netip.Prefix
	}{
		{"empty text", "", "line 1: empty network access document", nil},
		{"only a comment", "# no settings\n", "line 1: empty network access document", nil},
		{"too large", string(large), "line 1: network access document is larger than 256 KiB", nil},
		{"two documents", "version: 1\nmode: off\n---\nversion: 1\nmode: off\n", "line 3: exactly one document is allowed", nil},
		{"anchor", "version: 1\nmode: off\nnetworks: &empty []\n", "line 3: anchors are not allowed", nil},
		{"alias", "version: 1\nmode: &mode off\nmode: *mode\n", "line 3: aliases are not allowed", nil},
		{"anchor in a network", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: &range 203.0.113.0/28\n", `line 5: networks[0] "Office": anchors are not allowed`, nil},
		{"hidden line break U+0085", "version: 1\nmode: on\nnetworks:\n  # note\u0085  - {name: Hidden, range: 198.51.100.0/24}\n", "line 4: only LF or CRLF may end a line", nil},
		{"hidden line break U+2028", "version: 1\nmode: on\nnetworks:\n  # note\u2028  - {name: Hidden, range: 198.51.100.0/24}\n", "line 4: only LF or CRLF may end a line", nil},
		{"hidden line break U+2029", "version: 1\nmode: on\nnetworks:\n  # note\u2029  - {name: Hidden, range: 198.51.100.0/24}\n", "line 4: only LF or CRLF may end a line", nil},
		{"hidden line break CR", "version: 1\nmode: on\nnetworks:\n  # note\r  - {name: Hidden, range: 198.51.100.0/24}\n", "line 4: only LF or CRLF may end a line", nil},
		{"tag on the document", "!off\nversion: 1\nmode: on\n", "line 1: tags are not allowed", nil},
		{"tag on the list", "version: 1\nmode: on\nnetworks: !reset\n  - name: Office\n    range: 203.0.113.0/28\n", "line 3: tags are not allowed", nil},
		{"tag on a network", "version: 1\nmode: on\nnetworks:\n  - !disabled {name: Office, range: 203.0.113.0/28}\n", `line 4: networks[0] "Office": tags are not allowed`, nil},
		{"alias without an anchor", "*secret-value\n", "aliases are not allowed", nil},
		{"long unknown key", strings.Repeat("k", 50) + ": 1\n", `line 1: unknown key "` + strings.Repeat("k", 40) + `…"`, nil},
		{"long network name", "version: 1\nmode: on\nnetworks:\n  - name: " + strings.Repeat("n", 50) + "\n", `line 4: networks[0] "` + strings.Repeat("n", 40) + `…": range is required`, nil},
		{"standard tag on the list", "version: 1\nmode: off\nnetworks: !!seq []\n", "line 3: tags are not allowed", nil},
		{"standard tag on the document", "!!map {version: 1, mode: off}\n", "line 1: tags are not allowed", nil},
		{"standard tag on a value", "version: 1\nmode: !!str off\n", "line 2: tags are not allowed", nil},
		{"tag on a key", "version: 1\n!!str mode: off\n", "line 2: tags are not allowed", nil},
		{"UTF-16 with a hidden line break", utf16Text("version: 1\nmode: on\nnetworks:\n  # note\u2028  - {name: Hidden, range: 198.51.100.0/24}\n"), "line 1: the document must be UTF-8 text", nil},
		{"merge key", "version: 1\nmode: off\n<<: {mode: on}\n", "line 3: merge keys are not allowed", nil},
		{"unknown key", "version: 1\nmode: off\nnetwork: []\n", `line 3: unknown key "network"`, nil},
		{"unknown network key", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n    cidr: 203.0.113.0/28\n", `line 6: networks[0] "Office": unknown key "cidr"`, nil},
		{"duplicate key", "version: 1\nversion: 1\nmode: off\n", `line 2: duplicate key "version"`, nil},
		{"duplicate network key", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    name: Office\n    range: 203.0.113.0/28\n", `line 5: networks[0] "Office": duplicate key "name"`, nil},
		{"missing version", "mode: off\n", "line 1: version 1 is required", nil},
		{"other version", "version: 2\nmode: off\n", "line 1: version must be 1", nil},
		{"version text", `version: "1"` + "\nmode: off\n", "line 1: version must be a number", nil},
		{"missing mode", "version: 1\n", "line 1: mode is required", nil},
		{"mode true", "version: 1\nmode: true\n", "line 2: mode must be off, watch or on; true and false are not modes", nil},
		{"mode false", "version: 1\nmode: false\n", "line 2: mode must be off, watch or on; true and false are not modes", nil},
		{"wrong document type", "- version\n", "line 1: the document must be a mapping", nil},
		{"wrong mode type", "version: 1\nmode: [on]\n", "line 2: mode must be text", nil},
		{"wrong networks type", "version: 1\nmode: off\nnetworks: {}\n", "line 3: networks must be a list", nil},
		{"wrong network type", "version: 1\nmode: on\nnetworks:\n  - Office\n", "line 4: networks[0]: the network must be a mapping", nil},
		{"wrong name type", "version: 1\nmode: on\nnetworks:\n  - name: 4\n    range: 203.0.113.0/28\n", "line 4: networks[0]: name must be text", nil},
		{"missing name", "version: 1\nmode: on\nnetworks:\n  - range: 203.0.113.0/28\n", "line 4: networks[0]: name is required", nil},
		{"missing range", "version: 1\nmode: on\nnetworks:\n  - name: Office\n", `line 4: networks[0] "Office": range is required`, nil},
		{"invalid range", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: bad\n", `line 5: networks[0] "Office": invalid network range`, nil},
		{"overlap with trusted proxy", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n", `line 5: networks[0] "Office": network overlaps a trusted proxy`, []netip.Prefix{netip.MustParsePrefix("203.0.113.1/32")}},
		{"too many networks", crowded, "line 4: at most 100 networks are allowed", nil},
		{"duplicate range", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.1/28\n  - name: Office again\n    range: 203.0.113.2/28\n", `line 7: networks[1] "Office again": duplicate network range`, nil},
		{"wrong use", "version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n    use: people\n", `line 6: networks[0] "Office": use must be all or tokens`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := netaccess.ParseRule([]byte(tt.document), tt.trusted)
			if err == nil {
				t.Fatal("ParseRule accepted the document")
			}
			if err.Error() != tt.want {
				t.Fatalf("error = %q, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), base) {
				t.Fatalf("error repeats the document: %q", err)
			}
		})
	}
}

func TestParseRuleReadsGateway(t *testing.T) {
	audience := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tt := range []struct {
		name, document string
		want           netaccess.Gateway
	}{
		{"YAML", "version: 1\nmode: on\ngateway:\n  mode: watch\n  provider: cloudflare_access\n  team_domain: https://team.cloudflareaccess.com/\n  audience: " + audience + "\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n", netaccess.Gateway{Mode: "watch", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: audience}},
		{"JSON", `{"version":1,"mode":"off","gateway":{"mode":"on","provider":"google_iap","audience":"/projects/123/apps/456"}}`, netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123/apps/456"}},
		{"absent", "version: 1\nmode: off\n", netaccess.Gateway{Mode: "off"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule, err := netaccess.ParseRule([]byte(tt.document), nil)
			if err != nil {
				t.Fatal(err)
			}
			if rule.Gateway != tt.want {
				t.Fatalf("gateway = %+v, want %+v", rule.Gateway, tt.want)
			}
		})
	}
}

func TestParseRuleRefusesBadGatewayDocuments(t *testing.T) {
	audience := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	base := "version: 1\nmode: on\ngateway:\n  mode: on\n  provider: cloudflare_access\n  team_domain: team.cloudflareaccess.com\n  audience: " + audience + "\n"
	for _, tt := range []struct {
		name, document, want string
	}{
		{"unknown key", base[:len(base)-1] + "\n  keys_url: https://example.test\n", `line 8: unknown key "keys_url"`},
		{"not a mapping", "version: 1\nmode: on\ngateway: cloudflare\n", "line 3: gateway must be a mapping"},
		{"missing mode", "version: 1\nmode: on\ngateway:\n  provider: cloudflare_access\n  team_domain: team.cloudflareaccess.com\n  audience: " + audience + "\n", "line 3: gateway mode is required"},
		{"wrong mode type", "version: 1\nmode: on\ngateway:\n  mode: [on]\n", "line 4: gateway mode must be text"},
		{"missing provider", "version: 1\nmode: on\ngateway:\n  mode: on\n  team_domain: team.cloudflareaccess.com\n  audience: " + audience + "\n", "line 3: gateway provider is required"},
		{"bad team domain", "version: 1\nmode: on\ngateway:\n  mode: on\n  provider: cloudflare_access\n  team_domain: one.two.cloudflareaccess.com\n  audience: " + audience + "\n", "line 6: team domain must be one lower-case label before .cloudflareaccess.com"},
		{"bad audience", "version: 1\nmode: on\ngateway:\n  mode: on\n  provider: cloudflare_access\n  team_domain: team.cloudflareaccess.com\n  audience: abc\n", "line 7: audience must be exactly 64 lower-case hexadecimal characters"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := netaccess.ParseRule([]byte(tt.document), nil)
			if err == nil {
				t.Fatal("ParseRule accepted the document")
			}
			if err.Error() != tt.want {
				t.Fatalf("error = %q, want %q", err, tt.want)
			}
		})
	}
}
