package auth

import "testing"

func TestOIDCTwoFactorURLCarriesAnAdminReturnPath(t *testing.T) {
	s := NewStore(nil)
	app := LoginResult{SecondFactorMethod: SecondStepApp, CanUseRecoveryCode: true}
	if got := s.OIDCTwoFactorURL("https://admin.example.test/media", app); got != "" {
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
		if got := s.OIDCTwoFactorURL(tc.returnTo, app); got != tc.want {
			t.Errorf("OIDCTwoFactorURL(%q) = %q, want %q", tc.returnTo, got, tc.want)
		}
	}
	const passkey = "https://admin.example.test/login?redirect=%2Fmedia&sso=two_factor_passkey"
	if got := s.OIDCTwoFactorURL("https://admin.example.test/media", LoginResult{SecondFactorMethod: SecondStepPasskey, CanUseRecoveryCode: true}); got != passkey {
		t.Errorf("OIDCTwoFactorURL for a passkey = %q, want %q", got, passkey)
	}
	const stopped = "https://admin.example.test/login?redirect=%2Fmedia&sso=two_factor_app"
	if got := s.OIDCTwoFactorURL("https://admin.example.test/media", LoginResult{SecondFactorMethod: SecondStepApp}); got != stopped {
		t.Errorf("OIDCTwoFactorURL for an app that no longer counts = %q, want %q", got, stopped)
	}
}
