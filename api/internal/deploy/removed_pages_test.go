package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/slug"
)

func writePagesBuild(t *testing.T, outputDir, buildName string, files map[string]string) {
	t.Helper()
	buildDir := filepath.Join(outputDir, "builds", buildName)
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatalf("make build: %v", err)
	}
	for name, text := range files {
		path := filepath.Join(buildDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("make parent of %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatalf("write build file %s: %v", name, err)
		}
	}
	current := filepath.Join(outputDir, "current")
	_ = os.Remove(current)
	if err := os.Symlink(buildDir, current); err != nil {
		t.Fatalf("link current: %v", err)
	}
}

func successfulWrangler(t *testing.T, dir, redirectsLog string) string {
	t.Helper()
	return writeFakeWrangler(t, dir, `
if [ -f "$3/_redirects" ]; then cat "$3/_redirects" >> `+redirectsLog+`; fi
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d1.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
}

func TestRemovedPageAddressGetsARedirectInTheUploadedCopy(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	writePagesBuild(t, outputDir, "build-one", map[string]string{
		"index.html":       "<h1>home</h1>",
		"gone/index.html":  "<h1>gone</h1>",
		"gone.md":          "# Gone\n",
		"media/gone.png":   "png",
		"_astro/hashed.js": "asset",
		"404.html":         "not found",
		"_redirects":       "/old /new 301\n",
	})
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.Now = func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}

	writePagesBuild(t, outputDir, "build-two", map[string]string{
		"index.html":       "<h1>home</h1>",
		"_astro/hashed.js": "asset",
		"404.html":         "not found",
		"_redirects":       "/old /new 301\n",
	})
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatalf("read uploaded redirects: %v", err)
	}
	uploads := strings.Split(string(body), "/old /new 301\n")
	if len(uploads) != 3 {
		t.Fatalf("uploaded _redirects copies = %d, want 2; body:\n%s", len(uploads)-1, body)
	}
	second := uploads[2]
	for _, want := range []string{
		"/gone/ /removed_page 302\n",
		"/gone.md /removed_page 302\n",
		"/media/gone.png /removed_page 302\n",
	} {
		if !strings.Contains(second, want) {
			t.Errorf("second uploaded _redirects misses %q; second upload:\n%s", want, second)
		}
	}
	if strings.Contains(second, "/_astro/") || strings.Contains(second, "/404 ") {
		t.Errorf("second uploaded _redirects rules an excluded file:\n%s", second)
	}
	currentRedirects, err := os.ReadFile(filepath.Join(outputDir, "current", "_redirects"))
	if err != nil {
		t.Fatalf("read build redirects: %v", err)
	}
	if string(currentRedirects) != "/old /new 301\n" {
		t.Fatalf("build _redirects = %q, want only the site's own rule", currentRedirects)
	}
}

func TestRemovedPageRedirectTargetCannotBeAPageSlug(t *testing.T) {
	if slug.Valid("removed_page") {
		t.Fatal("removed_page is a valid page slug, want one Sill refuses")
	}
}
