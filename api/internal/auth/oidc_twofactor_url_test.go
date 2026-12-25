package auth

import "testing"

func TestOIDCTwoFactorURLCarriesAnAdminReturnPath(t *testing.T) {
	s := NewStore(nil)
	if got := s.OIDCTwoFactorURL("https://admin.example.test/media", SecondStepApp); got != "" {
		t.Fatalf("with single sign-on off = %q, want empty", got)
	}
	if err := s.ConfigureOIDC(OIDCConfig{
		Name: "Test IdP", IssuerURL: "https://idp.example.test", ClientID: "client", ClientSecret: "secret",
		CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
		AdminURL:    "https://admin.example.test/",
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ returnTo, want string }{
		{"https://admin.example.test/redirects?tab=not-found", "https://admin.example.test/login?redirect=%2Fredirects%3Ftab%3Dnot-found&sso=two_factor"},
		{"https://admin.example.test/", "https://admin.example.test/login?sso=two_factor"},
		{"https://site.example.test/blog", "https://admin.example.test/login?sso=two_factor"},
		{"https://admin.example.test.evil/x", "https://admin.example.test/login?sso=two_factor"},
		{"https://admin.example.test//evil.example", "https://admin.example.test/login?sso=two_factor"},
	} {
		if got := s.OIDCTwoFactorURL(tc.returnTo, SecondStepApp); got != tc.want {
			t.Errorf("OIDCTwoFactorURL(%q) = %q, want %q", tc.returnTo, got, tc.want)
		}
	}
	const passkey = "https://admin.example.test/login?redirect=%2Fmedia&sso=two_factor_passkey"
	if got := s.OIDCTwoFactorURL("https://admin.example.test/media", SecondStepPasskey); got != passkey {
		t.Errorf("OIDCTwoFactorURL for a passkey = %q, want %q", got, passkey)
	}
}
