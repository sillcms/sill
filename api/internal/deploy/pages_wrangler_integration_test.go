package deploy_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
)

func TestRealWranglerUploadsThroughTheCloudflareStandIn(t *testing.T) {
	wrangler, err := filepath.Abs(filepath.Join("..", "..", "..", "web", "node_modules", ".bin", "wrangler"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wrangler); err != nil {
		t.Skip("web/node_modules is not installed; run bun install in web/")
	}
	standin := newCloudflareStandIn(t)
	t.Setenv("CLOUDFLARE_API_BASE_URL", standin.server.URL+"/client/v4")
	outputDir := t.TempDir()
	webDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{
		"index.html": "<h1>wrangler integration</h1>",
		"about.html": "<h1>about the integration</h1>",
	})

	publisher := pagesTestPublisher(outputDir, webDir, wrangler)
	publisher.AccountID = "0123456789abcdef0123456789abcdef"
	publisher.Token = "cf-test-token"
	publisher.Timeout = 30 * 1e9
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish with the real Wrangler: %v", err)
	}

	var requests []string
	for _, request := range standin.requests {
		requests = append(requests, request.Method+" "+strings.TrimPrefix(request.URL.Path, "/client/v4"))
	}
	for _, want := range []string{
		"GET /accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one",
		"GET /accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/upload-token",
		"POST /pages/assets/check-missing",
		"POST /pages/assets/upload",
		"POST /pages/assets/upsert-hashes",
		"POST /accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/deployments",
		"GET /accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/deployments/deployment-one",
	} {
		found := false
		for _, got := range requests {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Wrangler requests miss %s; got %v", want, requests)
		}
	}

	state, err := deploy.ReadPagesState(outputDir, "site-one")
	if err != nil {
		t.Fatalf("ReadPagesState: %v", err)
	}
	if state.URL != "https://site-one.pages.dev" || state.Failure != "" {
		t.Fatalf("state = %+v, want a successful upload to the project address", state)
	}
	for name, want := range map[string]string{
		"index.html": "<h1>wrangler integration</h1>",
		"about.html": "<h1>about the integration</h1>",
	} {
		resp, err := http.Get(standin.server.URL + "/site/" + name)
		if err != nil {
			t.Fatalf("read the uploaded site from the stand-in: %v", err)
		}
		uploaded, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read uploaded body: %v", err)
		}
		if resp.StatusCode != http.StatusOK || string(uploaded) != want {
			t.Fatalf("stand-in served %s as status %d body %q, want the build file", name, resp.StatusCode, uploaded)
		}
	}
}
