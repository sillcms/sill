package sitecache

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/redirects"
)

const previewStateTestHeader = "X-Sill-Preview-State"

func themePreviewOrigin(state string, status int, renders *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if renders != nil {
			renders.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(previewStateTestHeader, state)
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "<html>preview %d</html>", status)
	})
}

func newThemePreviewDoor(t *testing.T, origin http.Handler, items ...redirects.Redirect) (*fiber.App, *fakeNotFound, *fakeRedirectHits) {
	t.Helper()
	table := &fakeRedirectTable{items: items}
	redirectCache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	notFound := &fakeNotFound{}
	hits := &fakeRedirectHits{}
	app, err := NewApp(Config{
		Origin:       server.URL,
		Cache:        NewMemoryStore(1 << 20),
		Redirects:    redirectCache,
		RedirectHits: hits,
		NotFound:     notFound,
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, notFound, hits
}

func previewRule(source, target string, status int) redirects.Redirect {
	return redirects.Redirect{ID: uuid.New(), SourcePath: source, Target: target, Status: status}
}

func wantPreviewHeaders(t *testing.T, header http.Header) {
	t.Helper()
	if got := header.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	if got := header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Errorf("X-Robots-Tag = %q, want noindex, nofollow", got)
	}
	if got := header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := header.Get("X-Cache-Tags"); got != "" {
		t.Errorf("X-Cache-Tags = %q, want none on a preview redirect", got)
	}
	if got := header.Get(previewStateTestHeader); got != "" {
		t.Errorf("%s leaked to the browser: %q", previewStateTestHeader, got)
	}
}

func TestThemePreviewFollowsRedirect(t *testing.T) {
	rule := previewRule("/old/", "/new/", http.StatusMovedPermanently)
	var renders atomic.Int64
	app, notFound, hits := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, &renders), rule)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, header, body := request(t, app, method, "/preview/lp_test/site/old/", nil)
		if status != http.StatusFound || header.Get("Location") != "/preview/lp_test/site/new/" {
			t.Fatalf("%s preview redirect = %d location %q, want 302 to /preview/lp_test/site/new/", method, status, header.Get("Location"))
		}
		if len(body) != 0 {
			t.Errorf("%s preview redirect body = %q, want empty", method, body)
		}
		wantPreviewHeaders(t, header)
	}
	if got := len(hits.hits); got != 0 {
		t.Errorf("recorded redirect hits = %d, want 0 for previews", got)
	}
	if got := len(notFound.paths); got != 0 {
		t.Errorf("recorded missing pages = %v, want none for previews", notFound.paths)
	}
}

func TestThemePreviewRedirectUsesTheFrontDoorPatternMatcher(t *testing.T) {
	rule := previewRule("/news/:year/:slug/", "/archive/:year/:slug/", http.StatusFound)
	rule.MatchKind = redirects.MatchPattern
	rule.Params = []string{"year", "slug"}
	app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)

	status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/news/2024/hello/", nil)
	want := "/preview/lp_test/site/archive/2024/hello/"
	if status != http.StatusFound || header.Get("Location") != want {
		t.Fatalf("pattern preview redirect = %d location %q, want 302 to %q", status, header.Get("Location"), want)
	}
}

func TestThemePreviewRedirectKeepsTargetQueryAndFragment(t *testing.T) {
	rule := previewRule("/old/", "/new/?from=redirect#details", http.StatusFound)
	app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)

	status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/?utm=kept-out", nil)
	want := "/preview/lp_test/site/new/?from=redirect#details"
	if status != http.StatusFound || header.Get("Location") != want {
		t.Fatalf("preview redirect = %d location %q, want 302 to %q", status, header.Get("Location"), want)
	}
}

// A browser keeps the fragment of the address it asked for unless the answer names
// one, so an empty fragment in a target has a meaning.
func TestThemePreviewRedirectKeepsAnEmptyFragment(t *testing.T) {
	rule := previewRule("/old/", "/new/#", http.StatusFound)
	app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)

	status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
	if want := "/preview/lp_test/site/new/#"; status != http.StatusFound || header.Get("Location") != want {
		t.Fatalf("preview redirect = %d location %q, want 302 to %q", status, header.Get("Location"), want)
	}
}

func TestThemePreviewOnlyWhenMissingRedirect(t *testing.T) {
	rule := previewRule("/old/", "/new/", http.StatusTemporaryRedirect)
	rule.OnlyWhenMissing = true

	t.Run("without a page", func(t *testing.T) {
		app, notFound, hits := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusNotFound, nil), rule)
		status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
		if status != http.StatusTemporaryRedirect || header.Get("Location") != "/preview/lp_test/site/new/" {
			t.Fatalf("missing preview page redirect = %d location %q, want 307 to /preview/lp_test/site/new/", status, header.Get("Location"))
		}
		wantPreviewHeaders(t, header)
		if len(hits.hits) != 0 || len(notFound.paths) != 0 {
			t.Errorf("preview redirect recorded hits %v or missing pages %v, want neither", hits.hits, notFound.paths)
		}
	})

	t.Run("with a page", func(t *testing.T) {
		app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)
		status, header, body := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
		if status != http.StatusOK || header.Get("Location") != "" || !strings.Contains(string(body), "preview 200") {
			t.Fatalf("existing preview page = %d location %q body %q, want the rendered page", status, header.Get("Location"), body)
		}
	})
}

func TestThemePreviewRedirectCanAnswerGone(t *testing.T) {
	for _, ruleStatus := range []int{http.StatusGone, http.StatusUnavailableForLegalReasons} {
		t.Run(fmt.Sprint(ruleStatus), func(t *testing.T) {
			rule := previewRule("/old/", "/new/", ruleStatus)
			app, _, hits := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusNotFound, nil), rule)

			status, header, body := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
			if status != ruleStatus || header.Get("Location") != "" || len(body) != 0 {
				t.Fatalf("preview redirect = %d location %q body %q, want a bare %d", status, header.Get("Location"), body, ruleStatus)
			}
			wantPreviewHeaders(t, header)
			if len(hits.hits) != 0 {
				t.Errorf("recorded redirect hits = %v, want none", hits.hits)
			}
		})
	}
}

func TestThemePreviewRedirectHostRewriting(t *testing.T) {
	t.Run("another host stays unchanged", func(t *testing.T) {
		rule := previewRule("/old/", "https://other.example/new/?x=1#top", http.StatusTemporaryRedirect)
		app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)
		status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
		if status != http.StatusTemporaryRedirect || header.Get("Location") != rule.Target {
			t.Fatalf("other-host preview redirect = %d location %q, want 307 to %q", status, header.Get("Location"), rule.Target)
		}
	})

	t.Run("the previewed host stays inside the preview", func(t *testing.T) {
		rule := previewRule("/old/", "https://example.com/new/?x=1#top", http.StatusFound)
		app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)
		status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
		want := "/preview/lp_test/site/new/?x=1#top"
		if status != http.StatusFound || header.Get("Location") != want {
			t.Fatalf("same-host preview redirect = %d location %q, want 302 to %q", status, header.Get("Location"), want)
		}
	})
}

func TestThemePreviewRedirectFollowsOneStepOfALoop(t *testing.T) {
	first := previewRule("/a/", "/b/", http.StatusFound)
	second := previewRule("/b/", "/a/", http.StatusFound)
	var renders atomic.Int64
	app, _, hits := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, &renders), first, second)

	status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/a/", nil)
	if status != http.StatusFound || header.Get("Location") != "/preview/lp_test/site/b/" {
		t.Fatalf("looping preview redirect = %d location %q, want one step to /preview/lp_test/site/b/", status, header.Get("Location"))
	}
	if got := renders.Load(); got != 1 {
		t.Errorf("renderer calls = %d, want the single token check of one redirect step", got)
	}
	if len(hits.hits) != 0 {
		t.Errorf("recorded redirect hits = %v, want none", hits.hits)
	}
}

// web/src/lib/theme-preview.test.ts reads the same list for the links of a preview.
func TestThemePreviewRedirectsOnlyToPages(t *testing.T) {
	raw, err := os.ReadFile("testdata/preview-pages.json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Pages    []string `json:"pages"`
		NotPages []string `json:"not_pages"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Pages) == 0 || len(list.NotPages) == 0 {
		t.Fatal("the list of examples is empty")
	}
	check := func(target, want string) {
		t.Helper()
		app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), previewRule("/old/", target, http.StatusFound))
		status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
		if status != http.StatusFound || header.Get("Location") != want {
			t.Errorf("preview redirect to %q = %d location %q, want 302 to %q", target, status, header.Get("Location"), want)
		}
	}
	for _, target := range list.Pages {
		check(target, "/preview/lp_test/site"+target)
	}
	for _, target := range list.NotPages {
		check(target, target)
		check("https://example.com"+target+"?v=2", "https://example.com"+target+"?v=2")
	}
}

func TestThemePreviewDoesNotRevealRedirectsForEndedPreview(t *testing.T) {
	for _, ended := range []struct {
		state  string
		status int
	}{
		{"expired", http.StatusGone},
		{"signed-out", http.StatusUnauthorized},
		{"forbidden", http.StatusForbidden},
		{"not-found", http.StatusNotFound},
		{"", http.StatusNotFound},
	} {
		t.Run("state "+ended.state, func(t *testing.T) {
			rule := previewRule("/old/", "/new/", http.StatusFound)
			app, _, hits := newThemePreviewDoor(t, themePreviewOrigin(ended.state, ended.status, nil), rule)

			status, header, body := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
			if want := fmt.Sprintf("preview %d", ended.status); status != ended.status || header.Get("Location") != "" || !strings.Contains(string(body), want) {
				t.Fatalf("ended preview = %d location %q body %q, want %q and no redirect", status, header.Get("Location"), body, want)
			}
			if len(hits.hits) != 0 {
				t.Errorf("recorded redirect hits = %v, want none", hits.hits)
			}
		})
	}
}

func TestThemePreviewNeverBuildsAddressFromUncleanTarget(t *testing.T) {
	for _, target := range []string{"//other.example/new/", "//example.com/new/", "/../outside/", "/double//slash/"} {
		t.Run(strings.ReplaceAll(target, "/", "_"), func(t *testing.T) {
			rule := previewRule("/old/", target, http.StatusFound)
			app, _, _ := newThemePreviewDoor(t, themePreviewOrigin("ok", http.StatusOK, nil), rule)
			status, header, _ := request(t, app, http.MethodGet, "/preview/lp_test/site/old/", nil)
			if status != http.StatusFound || header.Get("Location") != target {
				t.Fatalf("unclean target redirect = %d location %q, want 302 with the stored target unchanged", status, header.Get("Location"))
			}
		})
	}
}
