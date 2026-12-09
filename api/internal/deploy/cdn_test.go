package deploy_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
)

type cdnRequest struct {
	method string
	auth   string
	body   map[string][]string
}

func cdnServer(t *testing.T, status int) (*httptest.Server, *[]cdnRequest) {
	t.Helper()
	var got []cdnRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		got = append(got, cdnRequest{method: r.Method, auth: r.Header.Get("Fastly-Key"), body: body})
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server, &got
}

func TestCDNPurgeSendsTagsWithAuthHeader(t *testing.T) {
	server, got := cdnServer(t, http.StatusOK)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL), Method: http.MethodPost,
		AuthHeader: "Fastly-Key", Auth: "purge-token", Field: "surrogate_keys",
	})
	err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1", "site", "entry:1", ""}})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(*got) != 1 {
		t.Fatalf("requests = %d, want 1", len(*got))
	}
	req := (*got)[0]
	if req.method != http.MethodPost || req.auth != "purge-token" {
		t.Fatalf("method %q auth %q, want POST purge-token", req.method, req.auth)
	}
	if keys := req.body["surrogate_keys"]; strings.Join(keys, ",") != "entry:1,site" {
		t.Fatalf("surrogate_keys = %v, want [entry:1 site]", keys)
	}
}

func TestCDNPurgeSplitsLargeTagLists(t *testing.T) {
	server, got := cdnServer(t, http.StatusOK)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{URL: logging.Secret(server.URL), Method: http.MethodPost, Field: "tags"})
	tags := make([]string, 250)
	for i := range tags {
		tags[i] = fmt.Sprintf("entry:%03d", i)
	}
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: tags}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	var sizes []int
	sent := 0
	for _, req := range *got {
		sizes = append(sizes, len(req.body["tags"]))
		sent += len(req.body["tags"])
	}
	if fmt.Sprint(sizes) != "[100 100 50]" || sent != 250 {
		t.Fatalf("batch sizes = %v, want [100 100 50]", sizes)
	}
}

func TestCDNPurgeSkipsEmptyPublish(t *testing.T) {
	server, got := cdnServer(t, http.StatusOK)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{URL: logging.Secret(server.URL), Method: http.MethodPost, Field: "tags"})
	if err := p.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(*got) != 0 {
		t.Fatalf("requests = %d, want none for an event without tags", len(*got))
	}
}

func TestCDNPurgeFailsOnNon2xx(t *testing.T) {
	server, _ := cdnServer(t, http.StatusForbidden)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{URL: logging.Secret(server.URL), Method: http.MethodPost, Field: "tags"})
	err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"site"}})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("Publish error = %v, want one naming status 403", err)
	}
}

func TestCDNPurgeDoesNotFollowRedirects(t *testing.T) {
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL), Method: http.MethodPost, AuthHeader: "X-Key", Auth: "secret", Field: "tags",
	})
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"site"}}); err == nil {
		t.Fatal("Publish succeeded on a redirect")
	}
	if followed {
		t.Fatal("purge request followed the redirect")
	}
}

func TestCDNPurgeErrorsDoNotQuoteURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	for _, purgeURL := range []string{server.URL + "/purge?key=url-secret", "http://[::1]:namedport/purge?key=url-secret"} {
		p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{URL: logging.Secret(purgeURL), Method: http.MethodPost, Field: "tags"})
		err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"site"}})
		if err == nil {
			t.Fatalf("Publish to %s succeeded", purgeURL)
		}
		if strings.Contains(err.Error(), "url-secret") {
			t.Fatalf("error %q quotes the purge URL", err)
		}
	}
}
