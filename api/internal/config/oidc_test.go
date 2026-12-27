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

func TestLoadOIDCFurtherProviders(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_URL", "https://admin.example.test/")
	t.Setenv("OIDC_ISSUER_URL", "https://main.example.test")
	t.Setenv("OIDC_CLIENT_ID", "main-client")
	t.Setenv("OIDC_CLIENT_SECRET", "main-secret")
	t.Setenv("OIDC_PROVIDER_NAME", "Main SSO")
	t.Setenv("OIDC_PROVIDERS", "microsoft,okta-dev")
	t.Setenv("OIDC_MICROSOFT_ISSUER_URL", "https://login.microsoft.example.test")
	t.Setenv("OIDC_MICROSOFT_CLIENT_ID", "microsoft-client")
	t.Setenv("OIDC_MICROSOFT_CLIENT_SECRET", "microsoft-secret")
	t.Setenv("OIDC_MICROSOFT_NAME", "Microsoft")
	t.Setenv("OIDC_MICROSOFT_SELECT_ACCOUNT", "false")
	t.Setenv("OIDC_OKTA_DEV_ISSUER_URL", "https://okta.example.test")
	t.Setenv("OIDC_OKTA_DEV_CLIENT_ID", "okta-client")
	t.Setenv("OIDC_OKTA_DEV_CLIENT_SECRET", "okta-secret")
	t.Setenv("OIDC_OKTA_DEV_NAME", "Okta")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.OIDC.Providers) != 2 {
		t.Fatalf("further providers = %+v, want two", cfg.OIDC.Providers)
	}
	first, second := cfg.OIDC.Providers[0], cfg.OIDC.Providers[1]
	if first.Key != "microsoft" || first.ProviderName != "Microsoft" || first.IssuerURL != "https://login.microsoft.example.test" ||
		first.CallbackURL != "https://admin.example.test/api/v1/admin/session/oidc/callback/microsoft" || first.SelectAccount {
		t.Errorf("first provider = %+v", first)
	}
	if second.Key != "okta-dev" || second.CallbackURL != "https://admin.example.test/api/v1/admin/session/oidc/callback/okta-dev" || !second.SelectAccount {
		t.Errorf("second provider = %+v", second)
	}
	if second.ClientSecret.LogValue().String() == "okta-secret" {
		t.Error("further provider client secret is not redacted")
	}
}

func TestLoadOIDCFurtherProviderValidation(t *testing.T) {
	base := func(t *testing.T) {
		t.Helper()
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("ADMIN_URL", "https://admin.example.test")
		t.Setenv("OIDC_ISSUER_URL", "https://main.example.test")
		t.Setenv("OIDC_CLIENT_ID", "main-client")
		t.Setenv("OIDC_CLIENT_SECRET", "main-secret")
		t.Setenv("OIDC_PROVIDER_NAME", "Main SSO")
		t.Setenv("OIDC_PROVIDERS", "other")
		t.Setenv("OIDC_OTHER_ISSUER_URL", "https://other.example.test")
		t.Setenv("OIDC_OTHER_CLIENT_ID", "other-client")
		t.Setenv("OIDC_OTHER_CLIENT_SECRET", "other-secret")
		t.Setenv("OIDC_OTHER_NAME", "Other")
	}
	for _, tc := range []struct {
		name    string
		change  func(t *testing.T)
		wantErr string
	}{
		{"key with capitals", func(t *testing.T) { t.Setenv("OIDC_PROVIDERS", "Other") }, "lower-case"},
		{"main key reserved", func(t *testing.T) { t.Setenv("OIDC_PROVIDERS", "main") }, "reserved"},
		{"key whose name setting is the main provider's", func(t *testing.T) {
			t.Setenv("OIDC_PROVIDERS", "provider")
			t.Setenv("OIDC_PROVIDER_ISSUER_URL", "https://other.example.test")
			t.Setenv("OIDC_PROVIDER_CLIENT_ID", "other-client")
			t.Setenv("OIDC_PROVIDER_CLIENT_SECRET", "other-secret")
		}, "reserved"},
		{"duplicate key", func(t *testing.T) { t.Setenv("OIDC_PROVIDERS", "other,other") }, "listed twice"},
		{"too many", func(t *testing.T) { t.Setenv("OIDC_PROVIDERS", "a,b,c,d,e,f") }, "at most 5"},
		{"missing issuer", func(t *testing.T) { t.Setenv("OIDC_OTHER_ISSUER_URL", "") }, "OIDC_OTHER_ISSUER_URL is required"},
		{"plain http issuer", func(t *testing.T) { t.Setenv("OIDC_OTHER_ISSUER_URL", "http://other.example.test") }, "OIDC_OTHER_ISSUER_URL must use https"},
		{"missing secret", func(t *testing.T) { t.Setenv("OIDC_OTHER_CLIENT_SECRET", "") }, "OIDC_OTHER_CLIENT_SECRET"},
		{"missing name", func(t *testing.T) { t.Setenv("OIDC_OTHER_NAME", "") }, "OIDC_OTHER_NAME is required"},
		{"bad select account", func(t *testing.T) { t.Setenv("OIDC_OTHER_SELECT_ACCOUNT", "perhaps") }, "OIDC_OTHER_SELECT_ACCOUNT must be a boolean"},
		{"same issuer without slash", func(t *testing.T) { t.Setenv("OIDC_OTHER_ISSUER_URL", "https://main.example.test/") }, "same issuer"},
		{"same issuer with slash", func(t *testing.T) {
			t.Setenv("OIDC_ISSUER_URL", "https://main.example.test/")
			t.Setenv("OIDC_OTHER_ISSUER_URL", "https://main.example.test")
		}, "same issuer"},
		{"same issuer with nested trailing slashes", func(t *testing.T) {
			t.Setenv("OIDC_ISSUER_URL", "https://main.example.test/")
			t.Setenv("OIDC_OTHER_ISSUER_URL", "https://main.example.test//")
		}, "same issuer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base(t)
			tc.change(t)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load err = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}

	t.Run("further provider without main", func(t *testing.T) {
		base(t)
		t.Setenv("OIDC_ISSUER_URL", "")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_PROVIDERS requires OIDC_ISSUER_URL") {
			t.Fatalf("Load err = %v, want the main-provider requirement", err)
		}
	})
}

func TestLoadOIDCFurtherProviderGitHubKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_URL", "https://admin.example.test")
	t.Setenv("OIDC_ISSUER_URL", "https://main.example.test")
	t.Setenv("OIDC_CLIENT_ID", "main-client")
	t.Setenv("OIDC_CLIENT_SECRET", "main-secret")
	t.Setenv("OIDC_PROVIDER_NAME", "Main SSO")
	t.Setenv("OIDC_PROVIDERS", "github")
	t.Setenv("OIDC_GITHUB_ISSUER_URL", "https://oidc-github.example.test")
	t.Setenv("OIDC_GITHUB_CLIENT_ID", "oidc-client")
	t.Setenv("OIDC_GITHUB_CLIENT_SECRET", "oidc-secret")
	t.Setenv("OIDC_GITHUB_NAME", "GitHub IdP")
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load with an OpenID Connect provider keyed github: %v", err)
	}
	if len(cfg.OIDC.Providers) != 1 || cfg.OIDC.Providers[0].Key != "github" || cfg.OIDC.Providers[0].IssuerURL != "https://oidc-github.example.test" {
		t.Fatalf("providers = %+v, want the custom OpenID Connect provider keyed github", cfg.OIDC.Providers)
	}

	t.Setenv("GITHUB_CLIENT_ID", "github-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "github-secret")
	_, err = Load()
	if err == nil {
		t.Fatal("Load accepted OIDC_PROVIDERS key github together with GitHub sign-in")
	}
	for _, want := range []string{"OIDC_PROVIDERS", "GITHUB_CLIENT_ID", "GITHUB_CLIENT_SECRET", "rename"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("conflict error %q does not name %q", err, want)
		}
	}
}

func TestLoadGitHub(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_URL", "https://admin.example.test/")
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	cfg, err := Load()
	if err != nil || cfg.GitHub.ClientID != "" {
		t.Fatalf("Load without GitHub = %+v, %v; want it off", cfg.GitHub, err)
	}

	t.Setenv("GITHUB_CLIENT_ID", "github-client")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "required together") {
		t.Fatalf("Load with only GITHUB_CLIENT_ID err = %v, want the pair required", err)
	}
	t.Setenv("GITHUB_CLIENT_SECRET", "github-secret")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load with GitHub credentials: %v", err)
	}
	if cfg.GitHub.CallbackURL != "https://admin.example.test/api/v1/admin/session/oidc/callback/github" {
		t.Fatalf("GitHub callback = %q", cfg.GitHub.CallbackURL)
	}
	if cfg.GitHub.ClientSecret.LogValue().String() == "github-secret" {
		t.Fatal("GitHub client secret is not redacted")
	}

	t.Setenv("GITHUB_CLIENT_ID", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "required together") {
		t.Fatalf("Load with only GITHUB_CLIENT_SECRET err = %v, want the pair required", err)
	}
}

func TestLoadGitHubRequiresAdminURLInProduction(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("APP_ENV", "production")
	t.Setenv("ADMIN_URL", "")
	t.Setenv("GITHUB_CLIENT_ID", "github-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "github-secret")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ADMIN_URL") {
		t.Fatalf("Load in production without ADMIN_URL err = %v", err)
	}
}
