package deploy

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	siteEnvName      = regexp.MustCompile(`\bSITE_[A-Z0-9_]+\b`)
	processEnvSiteRe = regexp.MustCompile(`process\.env\.(SITE_[A-Z0-9_]+)`)
)

// webSiteEnvNames returns every SITE_* name the renderer's source reads.
func webSiteEnvNames(t *testing.T, webDir string) []string {
	t.Helper()
	seen := map[string]bool{}
	err := filepath.WalkDir(webDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "dist", ".astro":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.Contains(name, ".test.") {
			return nil
		}
		switch filepath.Ext(name) {
		case ".ts", ".mts", ".js", ".mjs", ".astro":
		default:
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range siteEnvName.FindAllString(string(src), -1) {
			seen[m] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// composeSiteEnvNames returns the keys of the x-site-env anchor in docker-compose.yml.
func composeSiteEnvNames(t *testing.T, compose string) []string {
	t.Helper()
	_, block, ok := strings.Cut(compose, "x-site-env: &site-env\n")
	if !ok {
		t.Fatal("docker-compose.yml has no x-site-env: &site-env block")
	}
	var names []string
	for _, line := range strings.Split(block, "\n") {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		key, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		names = append(names, key)
	}
	return names
}

func TestWebSiteSettingsReachStaticBuildsAndCompose(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	names := webSiteEnvNames(t, filepath.Join(root, "web"))
	if !slices.Contains(names, "SITE_NAME") {
		t.Fatalf("scan of web/ found %v; expected at least SITE_NAME", names)
	}
	compose, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	shared := composeSiteEnvNames(t, string(compose))
	for _, n := range names {
		if !buildEnvNames[n] {
			t.Errorf("web reads %s but static builds do not pass it: add it to buildEnvNames", n)
		}
		if !slices.Contains(shared, n) {
			t.Errorf("web reads %s but docker-compose.yml x-site-env does not set it", n)
		}
	}
	if got := strings.Count(string(compose), "<<: *site-env"); got != 3 {
		t.Errorf("docker-compose.yml merges x-site-env %d times, want 3 (api and web environment, web build args)", got)
	}
}

// The web image builds in server mode, and astro.config.mjs bakes what it reads into
// that build, so those settings must reach the image build, not only the container.
func TestWebBuildTimeSiteSettingsReachImageBuild(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	config, err := os.ReadFile(filepath.Join(root, "web", "astro.config.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range processEnvSiteRe.FindAllStringSubmatch(string(config), -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	if !slices.Contains(names, "SITE_URL") {
		t.Fatalf("scan of web/astro.config.mjs found %v; expected at least SITE_URL", names)
	}

	dockerfile, err := os.ReadFile(filepath.Join(root, "web", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if !regexp.MustCompile(`(?m)^ARG ` + n + `\b`).Match(dockerfile) {
			t.Errorf("astro.config.mjs reads %s but web/Dockerfile has no ARG %s", n, n)
		}
		if !strings.Contains(string(dockerfile), n+"=$"+n) {
			t.Errorf("astro.config.mjs reads %s but web/Dockerfile does not set ENV %s=$%s for the build", n, n, n)
		}
	}

	compose, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(composeWebBuildArgs(t, string(compose)), "<<: *site-env") {
		t.Error("docker-compose.yml web build.args does not merge x-site-env, so the image bakes in default site settings")
	}
}

// composeWebBuildArgs returns the trimmed lines under the web service's build.args.
func composeWebBuildArgs(t *testing.T, compose string) []string {
	t.Helper()
	_, web, ok := strings.Cut(compose, "\n  web:\n")
	if !ok {
		t.Fatal("docker-compose.yml has no web service")
	}
	_, args, ok := strings.Cut(web, "\n      args:\n")
	if !ok {
		t.Fatal("docker-compose.yml web service has no build.args")
	}
	var lines []string
	for _, line := range strings.Split(args, "\n") {
		if !strings.HasPrefix(line, "        ") {
			break
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	return lines
}
