package deploy

import (
	"slices"
	"testing"
)

func TestStaticBuildEnvironDropsSecrets(t *testing.T) {
	got := staticBuildEnviron([]string{
		"PATH=/usr/bin", "DATABASE_URL=postgres://x", "DEPLOY_HOOK_SECRET=s", "CMS_SIGNING_KEY=seed", "MEDIA_S3_ACCESS_KEY_ID=key", "MEDIA_S3_SECRET_ACCESS_KEY=secret", "MEDIA_S3_PREFIX=site/", "SITE_URL=https://example.com", "PUBLIC_INTERACTIVE_ORIGIN=https://forms.example.com",
	})
	want := []string{"PATH=/usr/bin", "MEDIA_S3_PREFIX=site/", "SITE_URL=https://example.com", "PUBLIC_INTERACTIVE_ORIGIN=https://forms.example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("build env = %v, want %v", got, want)
	}
}

func TestStaticBuildEnvironAllowList(t *testing.T) {
	got := staticBuildEnviron([]string{
		"PATH=/usr/bin", "OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer dummy", "PGPASSWORD=dummy",
		"HOME=/home/cms", "NODE_ENV=production", "BUN_INSTALL=/opt/bun", "ASTRO_TELEMETRY_DISABLED=1",
		"CMS_ADMIN_PASSWORD=x", "AWS_SECRET_ACCESS_KEY=x",
	})
	want := []string{"PATH=/usr/bin", "HOME=/home/cms", "NODE_ENV=production", "BUN_INSTALL=/opt/bun", "ASTRO_TELEMETRY_DISABLED=1"}
	if !slices.Equal(got, want) {
		t.Fatalf("build env = %v, want %v", got, want)
	}
}

func TestStaticBuildEnvironDropsPrefixedTokensAndKeepsTimezone(t *testing.T) {
	got := staticBuildEnviron([]string{
		"NODE_AUTH_TOKEN=npm", "BUN_AUTH_TOKEN=bun", "ASTRO_STUDIO_APP_TOKEN=astro", "SITE_DEPLOY_KEY=key", "TZ=Asia/Jerusalem", "SITE_NAME=Blog",
	})
	want := []string{"TZ=Asia/Jerusalem", "SITE_NAME=Blog"}
	if !slices.Equal(got, want) {
		t.Fatalf("build env = %v, want %v", got, want)
	}
}

func TestStaticBuildEnvironDropsCloudflarePagesCredentials(t *testing.T) {
	got := staticBuildEnviron([]string{
		"PATH=/usr/bin", "CLOUDFLARE_ACCOUNT_ID=account", "CLOUDFLARE_API_TOKEN=token", "CLOUDFLARE_PAGES_PROJECT=site",
	})
	want := []string{"PATH=/usr/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("build env = %v, want %v", got, want)
	}
}
