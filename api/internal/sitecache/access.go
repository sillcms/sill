package sitecache

import (
	"context"
	"net"
	"time"

	"github.com/gofiber/fiber/v3"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
)

// GatewayVerifier is the one pass checker the API and front door share.
type GatewayVerifier interface {
	Check(context.Context, gateway.Settings, []string) gateway.Result
}

// AccessDecision is the network and gateway outcome for one covered request.
type AccessDecision struct {
	Network       netaccess.Decision
	Gateway       gateway.Result
	NetworkDenied bool
	GatewayDenied bool
	Refusal       string
}

// Allowed reports whether neither switch refuses the request.
func (d AccessDecision) Allowed() bool { return d.Refusal == "" }

// GatewayUnavailable reports that the gateway itself cannot be checked.
func (d AccessDecision) GatewayUnavailable() bool {
	return d.Refusal == "gateway" && d.Gateway.Reason == "keys_unavailable"
}

// CheckNetworkAndGateway applies the network rule first and then the gateway
// rule. A watch mode is counted by the caller but never refuses here.
func CheckNetworkAndGateway(ctx context.Context, address string, trusted []*net.IPNet, bearer bool, rule netaccess.Rule, verifier GatewayVerifier, passValues []string) AccessDecision {
	out := AccessDecision{Network: CheckNetwork(address, trusted, bearer, rule)}
	out.NetworkDenied = (rule.Mode == "watch" || rule.Mode == "on") && !out.Network.Allowed
	if rule.Mode == "on" && out.NetworkDenied {
		out.Refusal = "network"
		return out
	}
	if rule.Gateway.Mode != "" && rule.Gateway.Mode != "off" {
		settings := gateway.Settings{Provider: rule.Gateway.Provider, TeamDomain: rule.Gateway.TeamDomain, Audience: rule.Gateway.Audience}
		if verifier == nil {
			out.Gateway = gateway.Result{Reason: "keys_unavailable"}
		} else {
			out.Gateway = verifier.Check(ctx, settings, passValues)
		}
		out.GatewayDenied = !out.Gateway.Passed
	}
	if rule.Gateway.Mode == "on" && out.GatewayDenied {
		out.Refusal = "gateway"
	}
	return out
}

// GatewayRefusalPage is what a person sees at /oauth/authorize, which a browser
// opens, when the gateway rule refuses them.
func GatewayRefusalPage(unavailable bool) (int, string) {
	if unavailable {
		return fiber.StatusServiceUnavailable, `<!doctype html><html lang="en"><title>Company sign-in can't be checked</title><h1>Company sign-in can't be checked</h1><p>Try again in a few minutes.</p></html>`
	}
	return fiber.StatusForbidden, `<!doctype html><html lang="en"><title>Company sign-in required</title><h1>Company sign-in required</h1><p>Open this page through your company's sign-in to continue.</p></html>`
}

// GatewayPassValues reads only the signed-pass header of the configured
// provider. The unsigned email headers of both providers are never read.
func GatewayPassValues(c fiber.Ctx, provider string) []string {
	name := gateway.CloudflarePassHeader
	if provider == "google_iap" {
		name = gateway.GoogleIAPPassHeader
	}
	raw := c.Request().Header.PeekAll(name)
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		values = append(values, string(value))
	}
	return values
}

// RecordAccessAttempt counts the network and gateway outcomes separately.
func RecordAccessAttempt(counter *netaccess.Counter, configured bool, rule netaccess.Rule, decision AccessDecision, address, kind, subject string, at time.Time) {
	if counter == nil || (rule.Mode != "watch" && rule.Mode != "on" && rule.Gateway.Mode != "watch" && rule.Gateway.Mode != "on") {
		return
	}
	if (rule.Mode == "watch" || rule.Mode == "on") && !decision.NetworkDenied {
		if !configured {
			counter.Used(decision.Network.NetworkID, at)
		}
	}
	if decision.NetworkDenied {
		counter.Record(netaccess.Attempt{Address: address, Kind: kind, Subject: subject, At: at, Blocked: rule.Mode == "on", Reason: "network"})
	}
	if decision.GatewayDenied {
		counter.Record(netaccess.Attempt{Address: address, Kind: kind, Subject: subject, At: at, Blocked: rule.Gateway.Mode == "on", Reason: "gateway"})
	}
}
