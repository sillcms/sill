package netaccess_test

import (
	"errors"
	"testing"

	"gocms/api/internal/netaccess"
)

func TestValidateGatewayNormalizesAndRefusesSettings(t *testing.T) {
	cloudflareAudience := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tt := range []struct {
		name string
		in   netaccess.Gateway
		want netaccess.Gateway
	}{
		{"off without provider", netaccess.Gateway{Mode: "off"}, netaccess.Gateway{Mode: "off"}},
		{"Cloudflare Access host", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: cloudflareAudience}, netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: cloudflareAudience}},
		{"Cloudflare Access pasted issuer", netaccess.Gateway{Mode: "watch", Provider: "cloudflare_access", TeamDomain: "https://team.cloudflareaccess.com/", Audience: cloudflareAudience}, netaccess.Gateway{Mode: "watch", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: cloudflareAudience}},
		{"Google IAP backend service", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/global/backendServices/987654321"}, netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/global/backendServices/987654321"}},
		{"Google IAP app", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/apps/987654321"}, netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/apps/987654321"}},
		{"Google IAP regional service", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/locations/europe-west1/services/backend"}, netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/123456789012/locations/europe-west1/services/backend"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := netaccess.ValidateGateway(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("ValidateGateway = %+v, want %+v", got, tt.want)
			}
		})
	}

	for _, tt := range []struct {
		name, field string
		in          netaccess.Gateway
	}{
		{"unknown mode", "gateway.mode", netaccess.Gateway{Mode: "require"}},
		{"watch without provider", "gateway.provider", netaccess.Gateway{Mode: "watch"}},
		{"unknown provider", "gateway.provider", netaccess.Gateway{Mode: "on", Provider: "other", Audience: cloudflareAudience}},
		{"Cloudflare without team domain", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", Audience: cloudflareAudience}},
		{"uppercase team domain", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "TEAM.cloudflareaccess.com", Audience: cloudflareAudience}},
		{"team domain with two labels", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "one.two.cloudflareaccess.com", Audience: cloudflareAudience}},
		{"team domain with a path", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com/path", Audience: cloudflareAudience}},
		{"team domain with a port", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com:443", Audience: cloudflareAudience}},
		{"Cloudflare short audience", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: "abc"}},
		{"Cloudflare non-hex audience", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: "g123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},
		{"Cloudflare without audience", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com"}},
		{"IAP with team domain", "gateway.team_domain", netaccess.Gateway{Mode: "on", Provider: "google_iap", TeamDomain: "team.cloudflareaccess.com", Audience: "/projects/1/apps/2"}},
		{"IAP audience with another shape", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/1/services/2"}},
		{"IAP audience without project number", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/abc/apps/2"}},
		{"IAP audience with a space", "gateway.audience", netaccess.Gateway{Mode: "on", Provider: "google_iap", Audience: "/projects/1/apps/two words"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := netaccess.ValidateGateway(tt.in)
			if err == nil {
				t.Fatal("ValidateGateway accepted the settings")
			}
			var validation netaccess.ValidationError
			if !errors.As(err, &validation) || validation.ValidationField() != tt.field {
				t.Fatalf("error = %#v, want field %q", err, tt.field)
			}
		})
	}
}
