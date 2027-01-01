package deploy_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/slug"
	"gocms/api/internal/testdb"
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
if [ -f "$3/_redirects" ]; then cat "$3/_redirects" >> `+staticShellQuote(redirectsLog)+`; fi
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

func TestRealWranglerUploadsRemovedPageRulesToTheCloudflareStandIn(t *testing.T) {
	wrangler, err := filepath.Abs(filepath.Join("..", "..", "..", "web", "node_modules", ".bin", "wrangler"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wrangler); err != nil {
		t.Skip("web/node_modules is not installed; run bun install in web/")
	}
	standin := newCloudflareStandIn(t)
	t.Setenv("CLOUDFLARE_API_BASE_URL", standin.server.URL+"/client/v4")
	outputDir, webDir := t.TempDir(), t.TempDir()
	writePagesBuild(t, outputDir, "build-one", map[string]string{
		"index.html":      "<h1>home</h1>",
		"gone/index.html": "<h1>gone</h1>",
		"_redirects":      "/old /new 301\n",
	})
	publisher := pagesTestPublisher(outputDir, webDir, wrangler)
	publisher.AccountID = "0123456789abcdef0123456789abcdef"
	publisher.Token = "cf-test-token"
	publisher.Timeout = 30 * 1e9
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish with the real Wrangler: %v", err)
	}
	writePagesBuild(t, outputDir, "build-two", map[string]string{
		"index.html": "<h1>home</h1>",
		"_redirects": "/old /new 301\n",
	})
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish with the real Wrangler: %v", err)
	}

	if want := "/old /new 301\n/gone/ /removed_page 302\n"; standin.redirects != want {
		t.Fatalf("uploaded _redirects = %q, want %q", standin.redirects, want)
	}
}

func countingWrangler(t *testing.T, dir, copiesDir string) string {
	t.Helper()
	return writeFakeWrangler(t, dir, `
n=$(ls `+staticShellQuote(copiesDir)+` 2>/dev/null | wc -l | tr -d ' ')
n=$((n + 1))
if [ -f "$3/_redirects" ]; then cp "$3/_redirects" `+staticShellQuote(copiesDir)+`/$n; fi
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d1.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
}

func TestARemovalIsForgottenWhenThePageReturnsOrAfterEightDays(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	copiesDir := filepath.Join(logDir, "copies")
	if err := os.Mkdir(copiesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"index.html":          "<h1>home</h1>",
		"returned/index.html": "<h1>returned</h1>",
		"expired/index.html":  "<h1>expired</h1>",
		"_redirects":          "",
	}
	writePagesBuild(t, outputDir, "build-one", files)
	publisher := pagesTestPublisher(outputDir, webDir, countingWrangler(t, logDir, copiesDir))
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	publisher.Now = func() time.Time { return now }
	publish := func() {
		t.Helper()
		if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}
	publish()

	delete(files, "returned/index.html")
	delete(files, "expired/index.html")
	writePagesBuild(t, outputDir, "build-two", files)
	publish()
	second, err := os.ReadFile(filepath.Join(copiesDir, "2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/returned/ /removed_page 302", "/expired/ /removed_page 302"} {
		if !strings.Contains(string(second), want) {
			t.Fatalf("second upload misses %q:\n%s", want, second)
		}
	}

	now = now.Add(7 * 24 * time.Hour)
	files["returned/index.html"] = "<h1>returned</h1>"
	writePagesBuild(t, outputDir, "build-three", files)
	publish()
	third, err := os.ReadFile(filepath.Join(copiesDir, "3"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(third), "/returned/ /removed_page 302") {
		t.Fatalf("third upload still redirects the page that returned:\n%s", third)
	}
	if !strings.Contains(string(third), "/expired/ /removed_page 302") {
		t.Fatalf("third upload misses the page still removed:\n%s", third)
	}

	now = now.Add(24 * time.Hour)
	publish()
	fourth, err := os.ReadFile(filepath.Join(copiesDir, "4"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fourth), "/expired/ /removed_page 302") {
		t.Fatalf("fourth upload still redirects a removal older than eight days:\n%s", fourth)
	}
}

func TestAFailedUploadLeavesTheLastSuccessfulFileListInCharge(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	copiesDir := filepath.Join(logDir, "copies")
	if err := os.Mkdir(copiesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(logDir, "count")
	wrangler := writeFakeWrangler(t, logDir, `
n=0
if [ -f `+staticShellQuote(countFile)+` ]; then n=$(cat `+staticShellQuote(countFile)+`); fi
n=$((n + 1))
printf '%s' "$n" > `+staticShellQuote(countFile)+`
if [ "$n" = 2 ]; then
  printf '%s\n' '{"type":"command-failed","version":1,"message":"upload failed"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
  exit 1
fi
if [ -f "$3/_redirects" ]; then cp "$3/_redirects" `+staticShellQuote(copiesDir)+`/$n; fi
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d1.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	files := map[string]string{"index.html": "<h1>home</h1>", "gone/index.html": "<h1>gone</h1>", "_redirects": ""}
	writePagesBuild(t, outputDir, "build-one", files)
	publisher := pagesTestPublisher(outputDir, webDir, wrangler)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}

	delete(files, "gone/index.html")
	writePagesBuild(t, outputDir, "build-two", files)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("second Publish error = nil, want the failed upload")
	}

	files["gone/index.html"] = "<h1>gone</h1>"
	writePagesBuild(t, outputDir, "build-three", files)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("third Publish: %v", err)
	}
	third, err := os.ReadFile(filepath.Join(copiesDir, "3"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(third), "/gone/ /removed_page 302") {
		t.Fatalf("the failed upload wrote a removal for a page that is back:\n%s", third)
	}
}

// lastUploadedRedirects publishes one build after another and returns the
// _redirects of the last upload.
func lastUploadedRedirects(t *testing.T, outputDir string, builds ...map[string]string) string {
	t.Helper()
	logDir := t.TempDir()
	last := filepath.Join(logDir, "last")
	publisher := pagesTestPublisher(outputDir, t.TempDir(), writeFakeWrangler(t, logDir, `
cp "$3/_redirects" `+staticShellQuote(last)+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d1.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`))
	for i, files := range builds {
		publishOnceWithBuild(t, publisher, outputDir, fmt.Sprintf("build-%d", i), files)
	}
	body, err := os.ReadFile(last)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestASiteRedirectWinsInEitherSpellingOfItsAddress(t *testing.T) {
	for _, source := range []string{"/%D7%91%D7%9C%D7%95%D7%92/*", "/%d7%91%d7%9c%d7%95%d7%92/:page/", "/בלוג/*"} {
		t.Run(source, func(t *testing.T) {
			own := source + " /blog/ 301\n"
			got := lastUploadedRedirects(t, t.TempDir(),
				map[string]string{"index.html": "home", "בלוג/a/index.html": "a", "_redirects": own},
				map[string]string{"index.html": "home", "_redirects": own},
			)
			if got != own {
				t.Fatalf("uploaded _redirects = %q, want only the site's own rule %q", got, own)
			}
		})
	}
}

func TestAPageThatOnlyChangesItsFinalSlashGetsNoRemovalRule(t *testing.T) {
	flat := map[string]string{"index.html": "home", "foo.html": "foo", "_redirects": ""}
	folder := map[string]string{"index.html": "home", "foo/index.html": "foo", "_redirects": ""}
	for name, builds := range map[string][]map[string]string{"to a folder": {flat, folder}, "to a file": {folder, flat}} {
		t.Run(name, func(t *testing.T) {
			if got := lastUploadedRedirects(t, t.TempDir(), builds...); got != "" {
				t.Fatalf("uploaded _redirects = %q, want no rule", got)
			}
		})
	}
}

func TestTheUploadCopyLeavesTheBuildAndTheOutputFolderAlone(t *testing.T) {
	outputDir, outside := t.TempDir(), filepath.Join(t.TempDir(), "shared.txt")
	if err := os.WriteFile(outside, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	writePagesBuild(t, outputDir, "build-one", map[string]string{"index.html": "home", "gone.html": "gone", "_redirects": ""})
	logDir := t.TempDir()
	seen := filepath.Join(logDir, "seen")
	publisher := pagesTestPublisher(outputDir, t.TempDir(), writeFakeWrangler(t, logDir, `
cat "$3/shared.txt" > `+staticShellQuote(seen)+` 2>/dev/null || true
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d1.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`))
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}

	stale := filepath.Join(outputDir, ".pages-upload-stale")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(stale, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	writePagesBuild(t, outputDir, "build-two", map[string]string{"index.html": "home", "_redirects": "", "_redirects.tmp": "mine"})
	buildDir := filepath.Join(outputDir, "builds", "build-two")
	link, err := filepath.Rel(buildDir, outside)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, filepath.Join(buildDir, "shared.txt")); err != nil {
		t.Fatal(err)
	}
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	if body, err := os.ReadFile(filepath.Join(buildDir, "_redirects.tmp")); err != nil || string(body) != "mine" {
		t.Errorf("the build's own _redirects.tmp = %q, %v; want it unchanged", body, err)
	}
	if body, err := os.ReadFile(seen); err != nil || string(body) != "shared" {
		t.Errorf("the uploaded relative link reads %q, %v; want the file it points to", body, err)
	}
	left, err := filepath.Glob(filepath.Join(outputDir, ".pages-upload-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("upload copies left in the output folder = %v, %v; want none", left, err)
	}
}

// Cloudflare can have taken an upload that Sill saw fail, as after a timeout.
func TestAPageFromAFailedUploadGetsARuleWhenItIsRemoved(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	writePagesBuild(t, outputDir, "build-one", map[string]string{"index.html": "home", "maybe/index.html": "maybe", "_redirects": ""})
	failing := pagesTestPublisher(outputDir, webDir, writeFakeWrangler(t, t.TempDir(), "exit 1\n"))
	if err := failing.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the failed upload")
	}
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publishOnceWithBuild(t, publisher, outputDir, "build-two", map[string]string{"index.html": "home", "_redirects": ""})
	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/maybe/ /removed_page 302\n"; string(body) != want {
		t.Fatalf("uploaded _redirects = %q, want %q", body, want)
	}
}

func TestAPageBackInAFailedUploadCountsAsRemovedAgain(t *testing.T) {
	outputDir, webDir := t.TempDir(), t.TempDir()
	start := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	without := map[string]string{"index.html": "home", "_redirects": ""}
	with := map[string]string{"index.html": "home", "gone/index.html": "gone", "_redirects": ""}
	redirectsLog := filepath.Join(t.TempDir(), "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, t.TempDir(), redirectsLog))
	publishAt := func(day int, build string, files map[string]string) {
		t.Helper()
		publisher.Now = func() time.Time { return start.AddDate(0, 0, day) }
		publishOnceWithBuild(t, publisher, outputDir, build, files)
	}
	publishAt(0, "build-one", with)
	publishAt(0, "build-two", without)

	failing := pagesTestPublisher(outputDir, webDir, writeFakeWrangler(t, t.TempDir(), "exit 1\n"))
	failing.Now = func() time.Time { return start.AddDate(0, 0, 7) }
	writePagesBuild(t, outputDir, "build-three", with)
	if err := failing.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the failed upload")
	}
	publishAt(7, "build-four", without)
	if err := os.Remove(redirectsLog); err != nil {
		t.Fatal(err)
	}
	publishAt(9, "build-five", without)
	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/gone/ /removed_page 302\n"; string(body) != want {
		t.Fatalf("two days after the second removal, _redirects = %q, want %q", body, want)
	}
}

func TestRemovalRulesOutliveABuildWithoutPublicFiles(t *testing.T) {
	empty := map[string]string{"404.html": "missing", "_redirects": ""}
	got := lastUploadedRedirects(t, t.TempDir(),
		map[string]string{"gone/index.html": "gone", "_redirects": ""}, empty, empty)
	if want := "/gone/ /removed_page 302\n"; got != want {
		t.Fatalf("uploaded _redirects = %q, want %q", got, want)
	}
}

func TestTheMissingAddressIsOneNoSiteRuleAnswers(t *testing.T) {
	for own, want := range map[string]string{
		"/:slug /archive/ 301\n":                          "/news/article/ /removed_page/removed_page 302\n",
		"/:slug /archive/ 301\n/removed_page/* /x/ 301\n": "",
		"/removed_page /x/ 301\n":                         "/news/article/ /removed_page/removed_page 302\n",
	} {
		t.Run(own, func(t *testing.T) {
			got := lastUploadedRedirects(t, t.TempDir(),
				map[string]string{"index.html": "home", "news/article/index.html": "a", "_redirects": own},
				map[string]string{"index.html": "home", "_redirects": own},
			)
			if rules := strings.Replace(got, own, "", 1); rules != want {
				t.Fatalf("uploaded _redirects = %q, want the site's rules and %q", got, want)
			}
		})
	}
}

func publishOnceWithBuild(t *testing.T, publisher *deploy.PagesPublisher, outputDir, buildName string, files map[string]string) {
	t.Helper()
	writePagesBuild(t, outputDir, buildName, files)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish %s: %v", buildName, err)
	}
}

func TestUnknownOrUnreadableUploadHistoryAddsNoRemovalRules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state string
	}{
		{"another project", `{"project":"site-two","url":"https://site-two.pages.dev","uploaded_at":"2026-12-31T11:00:00Z","uploaded":["/gone/"]}`},
		{"an unreadable state file", `{"project":`},
		{"an old state file", `{"project":"site-one","url":"https://site-one.pages.dev","uploaded_at":"2026-12-31T11:00:00Z"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(outputDir, "pages-upload.json"), []byte(tc.state), 0o600); err != nil {
				t.Fatal(err)
			}
			redirectsLog := filepath.Join(logDir, "redirects")
			publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
			publishOnceWithBuild(t, publisher, outputDir, "build-one", map[string]string{
				"index.html": "<h1>home</h1>",
				"_redirects": "",
			})

			body, err := os.ReadFile(redirectsLog)
			if err != nil {
				t.Fatalf("read uploaded redirects: %v", err)
			}
			if strings.Contains(string(body), "/removed_page 302") {
				t.Fatalf("unknown upload history added removal rules:\n%s", body)
			}
		})
	}
}

func TestASiteRedirectWinsOverARemovalRule(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	own := "/gone/ /replacement 301\n/news/:year/ /archive/:year/ 301\n"
	files := map[string]string{
		"index.html":            "<h1>home</h1>",
		"gone/index.html":       "<h1>gone</h1>",
		"news/2026/index.html":  "<h1>news</h1>",
		"unanswered/index.html": "<h1>unanswered</h1>",
		"_redirects":            own,
	}
	writePagesBuild(t, outputDir, "build-one", files)
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	delete(files, "gone/index.html")
	delete(files, "news/2026/index.html")
	delete(files, "unanswered/index.html")
	writePagesBuild(t, outputDir, "build-two", files)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	second, ok := strings.CutPrefix(string(body), own)
	if !ok {
		t.Fatalf("the first upload changed the site's own rules; body:\n%s", body)
	}
	if strings.Contains(second, "/gone/ /removed_page 302") || strings.Contains(second, "/news/2026/ /removed_page 302") {
		t.Fatalf("removal rules overrode the site's own redirects:\n%s", second)
	}
	if !strings.Contains(second, "/unanswered/ /removed_page 302") {
		t.Fatalf("second upload misses the address no site rule answers:\n%s", second)
	}
}

func writeRemovalHistory(t *testing.T, outputDir string, removed map[string]time.Time) {
	t.Helper()
	state := map[string]any{
		"project":  "site-one",
		"url":      "https://site-one.pages.dev",
		"uploaded": []string{},
		"removed":  removed,
	}
	body, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "pages-upload.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func TestRemovalRulesOverTheStaticLimitKeepPagesThenFilesNewestFirst(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	removed := map[string]time.Time{}
	for i := 0; i < 1500; i++ {
		removed[fmt.Sprintf("/p%04d/", i)] = now.Add(time.Duration(i) * time.Second)
	}
	for i := 0; i < 700; i++ {
		removed[fmt.Sprintf("/f%04d.bin", i)] = now.Add(time.Duration(i) * time.Second)
	}
	for i := 0; i < 100; i++ {
		removed[fmt.Sprintf("/pagefind/f%04d", i)] = now.Add(time.Duration(i) * time.Second)
	}
	writeRemovalHistory(t, outputDir, removed)
	writePagesBuild(t, outputDir, "build-one", map[string]string{
		"index.html": "<h1>home</h1>",
		"_redirects": "/old /new 301\n",
	})
	redirectsLog := filepath.Join(logDir, "redirects")
	logs := captureSlog(t)
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.Now = func() time.Time { return now.Add(24 * time.Hour) }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if got := strings.Count(text, " /removed_page 302\n"); got != 1999 {
		t.Fatalf("removal rules = %d, want 1999 beside the one static site rule", got)
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 4 || lines[1] != "/p1499/ /removed_page 302" || lines[2] != "/p1498/ /removed_page 302" {
		t.Fatalf("the newest pages do not lead the rules; first lines: %q", lines[:3])
	}
	if !strings.Contains(text, "/f0699.bin /removed_page 302\n") || strings.Contains(text, "/f0000.bin /removed_page 302\n") {
		t.Fatalf("the newest files are not kept oldest-first within the file group")
	}
	if strings.Contains(text, "/pagefind/") {
		t.Fatalf("pagefind removals won space over pages and files")
	}
	if !strings.Contains(logs.String(), "count=301") {
		t.Fatalf("log misses the number left out (301):\n%s", logs.String())
	}
}

// Wrangler counts every rule after the first one with * or a placeholder as a
// dynamic one, and drops all rules after the hundredth of those.
func TestRemovalRulesStandBeforeTheSitesFirstPatternRule(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	writeRemovalHistory(t, outputDir, map[string]time.Time{"/a/": now, "/b/": now.Add(-time.Hour)})
	writePagesBuild(t, outputDir, "build-one", map[string]string{
		"index.html": "<h1>home</h1>",
		"_redirects": "# rules: *\n/old /new 301\n/docs/* /guide/:splat 301\n/blog/page/1/ /blog/ 301\n",
	})
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.Now = func() time.Time { return now }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	want := "# rules: *\n/old /new 301\n/a/ /removed_page 302\n/b/ /removed_page 302\n/docs/* /guide/:splat 301\n/blog/page/1/ /blog/ 301\n"
	if string(body) != want {
		t.Fatalf("uploaded _redirects = %q, want %q", body, want)
	}
}

func TestRemovalSourcesTheRedirectsFormatCannotExpressAreLeftOutAndCounted(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	writeRemovalHistory(t, outputDir, map[string]time.Time{
		"/bad space/":                   now,
		"/bad*star/":                    now,
		"/:colon/":                      now,
		"/in:side/":                     now,
		"/question?mark/":               now,
		"/number#sign.pdf":              now,
		"/percent%20sign.pdf":           now,
		"/about/\ufeff":                 now,
		"/" + strings.Repeat("x", 1000): now,
	})
	writePagesBuild(t, outputDir, "build-one", map[string]string{"index.html": "<h1>home</h1>", "_redirects": ""})
	redirectsLog := filepath.Join(logDir, "redirects")
	logs := captureSlog(t)
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.Now = func() time.Time { return now }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "/removed_page 302") {
		t.Fatalf("an inexpressible source was written to _redirects:\n%s", body)
	}
	if !strings.Contains(logs.String(), "count=9") {
		t.Fatalf("log misses the number left out (9):\n%s", logs.String())
	}
}

func TestRemovalRulesStayOutOfTheBuildFolderAndSiteZip(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	files := map[string]string{
		"index.html":      "<h1>home</h1>",
		"gone/index.html": "<h1>gone</h1>",
		"_redirects":      "/old /new 301\n",
	}
	writePagesBuild(t, outputDir, "build-one", files)
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, filepath.Join(logDir, "redirects")))
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	delete(files, "gone/index.html")
	writePagesBuild(t, outputDir, "build-two", files)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	buildRedirects, err := os.ReadFile(filepath.Join(outputDir, "current", "_redirects"))
	if err != nil {
		t.Fatal(err)
	}
	if string(buildRedirects) != "/old /new 301\n" {
		t.Fatalf("build _redirects = %q, want only the site's own rule", buildRedirects)
	}
	zipPath := filepath.Join(logDir, "site.zip")
	if err := deploy.WriteSiteZip(t.Context(), filepath.Join(outputDir, "current"), zipPath); err != nil {
		t.Fatalf("WriteSiteZip: %v", err)
	}
	filesInZip := readZip(t, zipPath)
	if string(filesInZip["_redirects"]) != "/old /new 301\n" {
		t.Fatalf("ZIP _redirects = %q, want only the site's own rule", filesInZip["_redirects"])
	}
}

func TestRemovedPageRulesAlsoUseTheAdminSavedConnection(t *testing.T) {
	pool := testdb.Open(t)
	connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connectStoredSite(t, connections)
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	files := map[string]string{"index.html": "<h1>home</h1>", "gone/index.html": "<h1>gone</h1>", "_redirects": ""}
	writePagesBuild(t, outputDir, "build-one", files)
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.AccountID, publisher.Token, publisher.Project = "", "", ""
	publisher.Connections = connections
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	delete(files, "gone/index.html")
	writePagesBuild(t, outputDir, "build-two", files)
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "/gone/ /removed_page 302\n") {
		t.Fatalf("the admin-saved connection's upload misses the removed page rule:\n%s", body)
	}
}

func TestRemovedUploadAddressesFollowThePagesFileMapping(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	files := map[string]string{
		"index.html":          "<h1>home</h1>",
		"leaf.html":           "<h1>leaf</h1>",
		"branch/index.html":   "<h1>branch</h1>",
		"branch/leaf.html":    "<h1>branch leaf</h1>",
		"media/file.bin":      "file",
		"pagefind/index.json": "{}",
		"_redirects":          "",
	}
	writePagesBuild(t, outputDir, "build-one", files)
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	writePagesBuild(t, outputDir, "build-two", map[string]string{"404.html": "not found", "_redirects": ""})
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("second Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/ /removed_page 302",
		"/leaf /removed_page 302",
		"/branch/ /removed_page 302",
		"/branch/leaf /removed_page 302",
		"/media/file.bin /removed_page 302",
		"/pagefind/index.json /removed_page 302",
	} {
		if !strings.Contains(string(body), want+"\n") {
			t.Errorf("second upload misses %q; redirects:\n%s", want, body)
		}
	}
}

func TestARemovalRuleAtTheCharacterLimitIsWritten(t *testing.T) {
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	address := "/" + strings.Repeat("é", 981)
	writeRemovalHistory(t, outputDir, map[string]time.Time{address: now})
	writePagesBuild(t, outputDir, "build-one", map[string]string{"index.html": "<h1>home</h1>", "_redirects": ""})
	redirectsLog := filepath.Join(logDir, "redirects")
	publisher := pagesTestPublisher(outputDir, webDir, successfulWrangler(t, logDir, redirectsLog))
	publisher.Now = func() time.Time { return now }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	body, err := os.ReadFile(redirectsLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), address+" /removed_page 302\n") {
		t.Fatalf("a 1,000-character rule was left out; redirects:\n%s", body)
	}
}
