package netaccess

import (
	"net/netip"
	"time"
)

type Network struct {
	LastUsedAt *time.Time   `json:"last_used_at"`
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Range      netip.Prefix `json:"range"`
	Use        string       `json:"use"`
}

type Gateway struct {
	Mode       string `json:"mode"`
	Provider   string `json:"provider,omitempty"`
	TeamDomain string `json:"team_domain,omitempty"`
	Audience   string `json:"audience,omitempty"`
}

// SameApplication reports whether a pass for other is also one for g.
func (g Gateway) SameApplication(other Gateway) bool {
	g.Mode = other.Mode
	return g == other
}

type Rule struct {
	Mode     string    `json:"mode"`
	Networks []Network `json:"networks"`
	Gateway  Gateway   `json:"gateway"`
}

type Decision struct {
	Allowed   bool   `json:"allowed"`
	NetworkID string `json:"network_id,omitempty"`
}

func Check(address string, bearer bool, rule Rule) Decision {
	addr, err := netip.ParseAddr(address)
	if err != nil || addr.Zone() != "" {
		return Decision{}
	}
	addr = addr.Unmap()
	for _, network := range rule.Networks {
		if network.Range.Contains(addr) && (network.Use == "all" || network.Use == "tokens" && bearer) {
			return Decision{Allowed: true, NetworkID: network.ID}
		}
	}
	return Decision{}
}
