package netaccess

import (
	"fmt"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

type NetworkInput struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Range string `json:"range"`
	Use   string `json:"use"`
}

type ValidationError struct{ Msg, Field string }

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

func Validate(mode string, inputs []NetworkInput, trusted []netip.Prefix) (Rule, error) {
	if mode != "off" && mode != "watch" && mode != "on" {
		return Rule{}, ValidationError{"mode must be off, watch or on", "mode"}
	}
	if len(inputs) > 100 {
		return Rule{}, ValidationError{"at most 100 networks are allowed", "networks"}
	}
	rule := Rule{Mode: mode, Networks: make([]Network, 0, len(inputs))}
	ranges := make(map[netip.Prefix]bool)
	ids := make(map[string]bool)
	for i, in := range inputs {
		field := fmt.Sprintf("networks.%d", i)
		if in.ID == "" || ids[in.ID] {
			return Rule{}, ValidationError{"network id must be unique and nonempty", field + ".id"}
		}
		ids[in.ID] = true
		if !utf8.ValidString(in.Name) || utf8.RuneCountInString(in.Name) < 1 || utf8.RuneCountInString(in.Name) > 80 {
			return Rule{}, ValidationError{"name must have 1 to 80 characters", field + ".name"}
		}
		for _, r := range in.Name {
			if unicode.IsControl(r) {
				return Rule{}, ValidationError{"name must not contain control characters", field + ".name"}
			}
		}
		if in.Use != "all" && in.Use != "tokens" {
			return Rule{}, ValidationError{"use must be all or tokens", field + ".use"}
		}
		prefix, err := netip.ParsePrefix(in.Range)
		if err != nil {
			addr, addrErr := netip.ParseAddr(in.Range)
			if addrErr != nil || addr.Zone() != "" {
				return Rule{}, ValidationError{"invalid network range", field + ".range"}
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		if prefix.Addr().Is4In6() {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		if !prefix.IsValid() || prefix.Addr().Is4() && prefix.Bits() < 8 || prefix.Addr().Is6() && prefix.Bits() < 16 {
			return Rule{}, ValidationError{"range must be at least /8 for IPv4 or /16 for IPv6", field + ".range"}
		}
		prefix = prefix.Masked()
		if ranges[prefix] {
			return Rule{}, ValidationError{"duplicate network range", field + ".range"}
		}
		ranges[prefix] = true
		for _, proxy := range trusted {
			if proxy.Addr().Is4In6() {
				proxy = netip.PrefixFrom(proxy.Addr().Unmap(), proxy.Bits()-96)
			}
			if prefix.Overlaps(proxy) {
				return Rule{}, ValidationError{"network overlaps a trusted proxy", field + ".range"}
			}
		}
		rule.Networks = append(rule.Networks, Network{ID: in.ID, Name: in.Name, Range: prefix, Use: in.Use})
	}
	return rule, nil
}

// ValidateGateway checks one sign-in gateway's settings and normalizes the
// pasted team domain to its bare host name. An empty mode is the absent
// gateway's mode: off.
func ValidateGateway(in Gateway) (Gateway, error) {
	if in.Mode == "" {
		in.Mode = "off"
	}
	if in.Mode != "off" && in.Mode != "watch" && in.Mode != "on" {
		return Gateway{}, ValidationError{"gateway mode must be off, watch or on", "gateway.mode"}
	}
	if in.Provider == "" {
		if in.Mode != "off" {
			return Gateway{}, ValidationError{"gateway provider is required", "gateway.provider"}
		}
		if in.TeamDomain != "" || in.Audience != "" {
			return Gateway{}, ValidationError{"gateway provider is required", "gateway.provider"}
		}
		return Gateway{Mode: "off"}, nil
	}
	if in.Provider != "cloudflare_access" && in.Provider != "google_iap" {
		return Gateway{}, ValidationError{"gateway provider must be cloudflare_access or google_iap", "gateway.provider"}
	}
	if in.Provider == "cloudflare_access" {
		domain, ok := cloudflareTeamDomain(in.TeamDomain)
		if !ok {
			return Gateway{}, ValidationError{"team domain must be one lower-case label before .cloudflareaccess.com", "gateway.team_domain"}
		}
		in.TeamDomain = domain
		if !validCloudflareAudience(in.Audience) {
			return Gateway{}, ValidationError{"audience must be exactly 64 lower-case hexadecimal characters", "gateway.audience"}
		}
		return in, nil
	}
	if in.TeamDomain != "" {
		return Gateway{}, ValidationError{"team domain is only for Cloudflare Access", "gateway.team_domain"}
	}
	if !validIAPAudience(in.Audience) {
		return Gateway{}, ValidationError{"audience must be a Google IAP audience", "gateway.audience"}
	}
	return in, nil
}

func cloudflareTeamDomain(in string) (string, bool) {
	host := strings.TrimPrefix(in, "https://")
	host = strings.TrimSuffix(host, "/")
	if strings.ContainsAny(host, "/:@") || !strings.HasSuffix(host, ".cloudflareaccess.com") {
		return "", false
	}
	label := strings.TrimSuffix(host, ".cloudflareaccess.com")
	if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return "", false
	}
	for _, r := range label {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return "", false
	}
	return host, true
}

func validCloudflareAudience(audience string) bool {
	if len(audience) != 64 {
		return false
	}
	for _, r := range audience {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			continue
		}
		return false
	}
	return true
}

func validIAPAudience(audience string) bool {
	if len(audience) > 512 {
		return false
	}
	rest, ok := strings.CutPrefix(audience, "/projects/")
	if !ok {
		return false
	}
	number, rest, ok := strings.Cut(rest, "/")
	if !ok || number == "" {
		return false
	}
	for _, r := range number {
		if r < '0' || r > '9' {
			return false
		}
	}
	for _, prefix := range []string{"global/backendServices/", "apps/"} {
		if id, ok := strings.CutPrefix(rest, prefix); ok {
			return validIAPAudiencePart(id)
		}
	}
	if location, ok := strings.CutPrefix(rest, "locations/"); ok {
		region, service, ok := strings.Cut(location, "/services/")
		if !ok || !validIAPRegion(region) {
			return false
		}
		return validIAPAudiencePart(service)
	}
	return false
}

func validIAPRegion(region string) bool {
	if region == "" {
		return false
	}
	for _, r := range region {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validIAPAudiencePart(part string) bool {
	if part == "" {
		return false
	}
	for _, r := range part {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~-", r) {
			continue
		}
		return false
	}
	return true
}
