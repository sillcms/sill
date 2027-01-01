package netaccess

import (
	"fmt"
	"net/netip"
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
