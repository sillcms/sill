package config

import (
	"strings"
	"testing"
)

func TestLoadOIDC(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_URL", "https://admin.example.test/")
	cfg, err := Load()
	if err != nil || cfg.OIDC.IssuerURL != "" {
		t.Fatalf("Load without OIDC = %+v, %v; want it off", cfg.OIDC, err)
	}

	t.Setenv("OIDC_ISSUER_URL", "https://accounts.google.com")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_CLIENT_SECRET") {
		t.Fatalf("Load without client credentials err = %v", err)
	}
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("OIDC_CLIENT_SECRET", "shh")
	t.Setenv("OIDC_RETURN_ORIGINS", "https://site.example.test/, ")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.OIDC.ProviderName != "Google" || cfg.OIDC.CallbackURL != "https://admin.example.test/api/v1/admin/session/oidc/callback" ||
		len(cfg.OIDC.ReturnOrigins) != 1 || cfg.OIDC.ReturnOrigins[0] != "https://site.example.test" {
		t.Fatalf("OIDC = %+v", cfg.OIDC)
	}
	if cfg.OIDC.ClientSecret.LogValue().String() == "shh" {
		t.Fatal("client secret is not redacted")
	}
	if !cfg.OIDC.SelectAccount {
		t.Error("OIDC.SelectAccount = false, want the default true")
	}
	t.Setenv("OIDC_SELECT_ACCOUNT", "false")
	cfg, err = Load()
	if err != nil || cfg.OIDC.SelectAccount {
		t.Fatalf("OIDC_SELECT_ACCOUNT=false loaded %+v, %v; want false and no error", cfg.OIDC, err)
	}
	t.Setenv("OIDC_SELECT_ACCOUNT", "perhaps")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_SELECT_ACCOUNT must be a boolean") {
		t.Fatalf("OIDC_SELECT_ACCOUNT=perhaps err = %v, want a boolean refusal", err)
	}
	t.Setenv("OIDC_SELECT_ACCOUNT", "true")

	t.Setenv("OIDC_ISSUER_URL", "https://login.example.test")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_PROVIDER_NAME") {
		t.Fatalf("Load without a name for another issuer err = %v", err)
	}
	t.Setenv("OIDC_PROVIDER_NAME", "Example SSO")
	t.Setenv("OIDC_RETURN_ORIGINS", "https://site.example.test/path")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_RETURN_ORIGINS") {
		t.Fatalf("Load with a return origin path err = %v", err)
	}
}

func TestLoadOIDCRequiresAdminURLInProduction(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("APP_ENV", "production")
	t.Setenv("ADMIN_URL", "")
	t.Setenv("OIDC_ISSUER_URL", "https://accounts.google.com")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("OIDC_CLIENT_SECRET", "shh")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ADMIN_URL") {
		t.Fatalf("Load in production without ADMIN_URL err = %v", err)
	}
}

func TestLoadOIDCRefusesPlainHTTPOutsideLoopback(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_URL", "https://admin.example.test")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("OIDC_CLIENT_SECRET", "shh")
	t.Setenv("OIDC_PROVIDER_NAME", "Example SSO")
	t.Setenv("OIDC_ISSUER_URL", "http://login.example.test")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("Load with a plain HTTP issuer outside loopback err = %v, want a loopback refusal", err)
	}

	for _, issuer := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		t.Setenv("OIDC_ISSUER_URL", issuer)
		if _, err := Load(); err != nil {
			t.Fatalf("Load with loopback issuer %s err = %v, want nil", issuer, err)
		}
	}
}
