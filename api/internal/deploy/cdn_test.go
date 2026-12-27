package deploy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1", "comments:00000000-0000-4000-8000-000000000001", "site", "entry:1", ""}})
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
	if keys := req.body["surrogate_keys"]; strings.Join(keys, ",") != "comments:00000000-0000-4000-8000-000000000001,entry:1,site" {
		t.Fatalf("surrogate_keys = %v, want [comments:00000000-0000-4000-8000-000000000001 entry:1 site]", keys)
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

type urlPurge struct {
	path, body, contentType string
}

func urlCDN(t *testing.T) (*httptest.Server, *[]urlPurge) {
	t.Helper()
	var got []urlPurge
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		got = append(got, urlPurge{path: r.URL.Path, body: string(body), contentType: r.Header.Get("Content-Type")})
	}))
	t.Cleanup(server.Close)
	return server, &got
}

func pageURLs(n int) []string {
	urls := make([]string, n)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://www.example.com/blog/post-%d/", i)
	}
	return urls
}

// urlPublisher purges by URL with batches of 30 and a cap of 70 URLs; a
// non-empty purgeAll body also configures the purge-everything endpoint.
func urlPublisher(server *httptest.Server, purgeAll string, urls []string) *deploy.CDNPurgePublisher {
	s := deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL + "/files"), Method: http.MethodPost, Field: "files", Batch: 30, MaxURLs: 70,
		URLs: func(context.Context, []string) ([]string, error) { return urls, nil },
	}
	if purgeAll != "" {
		s.PurgeAllURL = logging.Secret(server.URL + "/all")
		s.PurgeAllBody = purgeAll
	}
	return deploy.NewCDNPurgePublisher(s)
}

func sentFiles(t *testing.T, got []urlPurge) (sizes []int, sent []string) {
	t.Helper()
	for _, req := range got {
		if req.path != "/files" {
			t.Fatalf("request to %s, want only /files", req.path)
		}
		var body map[string][]string
		if err := json.Unmarshal([]byte(req.body), &body); err != nil {
			t.Fatalf("body %q: %v", req.body, err)
		}
		sizes = append(sizes, len(body["files"]))
		sent = append(sent, body["files"]...)
	}
	return sizes, sent
}

func TestCDNURLPurgeSendsExpandedURLsInBatches(t *testing.T) {
	server, got := urlCDN(t)
	var gotTags []string
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL + "/files"), Method: http.MethodPost, Field: "files", Batch: 30, MaxURLs: 100,
		URLs: func(_ context.Context, tags []string) ([]string, error) { gotTags = tags; return pageURLs(65), nil },
	})
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1", "entry:1", "list:post:en"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if strings.Join(gotTags, ",") != "entry:1,list:post:en" {
		t.Fatalf("expanded tags = %v, want [entry:1 list:post:en]", gotTags)
	}
	sizes, sent := sentFiles(t, *got)
	if fmt.Sprint(sizes) != "[30 30 5]" || strings.Join(sent, ",") != strings.Join(pageURLs(65), ",") {
		t.Fatalf("batch sizes = %v, sent %d URLs, want [30 30 5] with every URL once in order", sizes, len(sent))
	}
}

func TestCDNURLPurgeCallsPurgeAllForSiteTag(t *testing.T) {
	server, got := urlCDN(t)
	p := urlPublisher(server, `{"purge_everything":true}`, pageURLs(3))
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1", "site"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(*got) != 1 || (*got)[0].path != "/all" || (*got)[0].body != `{"purge_everything":true}` || (*got)[0].contentType != "application/json" {
		t.Fatalf("requests = %+v, want one purge-everything call", *got)
	}
}

func TestCDNURLPurgeOverCapCallsPurgeAll(t *testing.T) {
	server, got := urlCDN(t)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL + "/files"), Method: http.MethodPost, Field: "files", Batch: 30, MaxURLs: 70,
		PurgeAllURL: logging.Secret(server.URL + "/all"),
		URLs:        func(context.Context, []string) ([]string, error) { return pageURLs(71), nil },
	})
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"lang:en"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(*got) != 1 || (*got)[0].path != "/all" || (*got)[0].body != "" || (*got)[0].contentType != "" {
		t.Fatalf("requests = %+v, want one purge-everything call without a body", *got)
	}
}

func TestCDNURLPurgeWithoutPurgeAllSendsCappedList(t *testing.T) {
	server, got := urlCDN(t)
	p := urlPublisher(server, "", pageURLs(100))
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"site"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	sizes, sent := sentFiles(t, *got)
	if fmt.Sprint(sizes) != "[30 30 10]" || strings.Join(sent, ",") != strings.Join(pageURLs(70), ",") {
		t.Fatalf("batch sizes = %v, want the first 70 URLs in [30 30 10]", sizes)
	}
}

func TestCDNURLPurgeFailsWhenExpansionFails(t *testing.T) {
	server, got := urlCDN(t)
	p := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(server.URL), Method: http.MethodPost, Field: "files", MaxURLs: 10,
		URLs: func(context.Context, []string) ([]string, error) { return nil, errors.New("db down") },
	})
	if err := p.Publish(t.Context(), deploy.PublishEvent{Tags: []string{"entry:1"}}); err == nil {
		t.Fatal("Publish succeeded although the URL expansion failed")
	}
	if len(*got) != 0 {
		t.Fatalf("requests = %d, want none", len(*got))
	}
}
