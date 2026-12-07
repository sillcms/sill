package deploy

import (
	"slices"
	"testing"
)

func TestStaticBuildEnvironDropsSecrets(t *testing.T) {
	got := staticBuildEnviron([]string{
		"PATH=/usr/bin", "DATABASE_URL=postgres://x", "DEPLOY_HOOK_SECRET=s", "CMS_SIGNING_KEY=seed", "SITE_URL=https://example.com",
	})
	want := []string{"PATH=/usr/bin", "SITE_URL=https://example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("build env = %v, want %v", got, want)
	}
}
