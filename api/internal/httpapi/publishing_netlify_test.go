package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
)

type netlifyTransport struct{ target *url.URL }

func (n netlifyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme = n.target.Scheme
	clone.URL.Host = n.target.Host
	return http.DefaultTransport.RoundTrip(clone)
}

func TestPublishingNetlifyConnection(t *testing.T) {
	const siteID = "c687c18f-5689-4564-b909-48e7fd5dc409"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" {
			t.Errorf("connection check wrote to Netlify")
		}
		if r.URL.Path == "/api/v1/sites" {
			_, _ = fmt.Fprintf(w, `[{"id":%q,"name":"site","ssl_url":"https://site.netlify.app"}]`, siteID)
			return
		}
		if r.URL.Path != "/api/v1/sites/"+siteID {
			t.Errorf("site read did not use id: %s", r.URL.Path)
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"site","ssl_url":"https://site.netlify.app"}`, siteID)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"netlify": deploy.NewNetlifyHost(&http.Client{Transport: netlifyTransport{target}})}
	})
	for _, body := range []string{`{"kind":"netlify","key":"fixture-key","account_id":"forbidden"}`, `{"kind":"netlify","key":"fixture-key","project":"site"}`} {
		status, answer := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, body)
		if status != 422 {
			t.Fatalf("invalid request = %d %s", status, answer)
		}
	}
	if calls != 0 {
		t.Fatal("invalid identifiers reached Netlify")
	}
	body := fmt.Sprintf(`{"kind":"netlify","key":"fixture-key","project":%q}`, siteID)
	status, answer := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, body)
	if status != 200 {
		t.Fatalf("Netlify key check = %d %s", status, answer)
	}
	status, answer = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, body)
	if status != 200 {
		t.Fatalf("Netlify connect = %d %s", status, answer)
	}
	c := dataOf[deploy.HostConnection](t, answer)
	if c.ProjectID != siteID || c.Project != "site" || c.Kind != "netlify" || c.Label != "Netlify" || c.AccountID != "" {
		t.Fatalf("connection = %+v", c)
	}
	if strings.Contains(string(answer), "fixture-key") {
		t.Fatal("key leaked")
	}
	status, answer = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, "")
	if status != 200 {
		t.Fatalf("retest = %d %s", status, answer)
	}
	status, answer = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement"}`, quotedHostVersion(c.Version))
	if status != 204 {
		t.Fatalf("replace = %d %s", status, answer)
	}
	status, answer = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != 200 {
		t.Fatal(status)
	}
	state := dataOf[publishingStatus](t, answer)
	status, answer = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(state.Connection.Version))
	if status != 204 {
		t.Fatalf("disconnect = %d %s", status, answer)
	}
}

func TestPublishingNetlifyPermissionFailureNamesNetlify(t *testing.T) {
	const siteID = "c687c18f-5689-4564-b909-48e7fd5dc409"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sites" {
			_, _ = fmt.Fprintf(w, `[{"id":%q,"name":"site","ssl_url":"https://site.netlify.app"}]`, siteID)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"site","ssl_url":"https://site.netlify.app","prevent_non_git_prod_deploys":true}`, siteID)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"netlify": deploy.NewNetlifyHost(&http.Client{Transport: netlifyTransport{target}})}
	})
	body := fmt.Sprintf(`{"kind":"netlify","key":"fixture-key","project":%q}`, siteID)
	status, answer := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, body)
	if status != 422 || !strings.Contains(string(answer), "The Netlify site prevents production deploys through the API.") {
		t.Fatalf("restricted Netlify site = %d %s", status, answer)
	}
	if strings.Contains(string(answer), "Cloudflare Pages") {
		t.Fatal("Netlify publishing refusal names Cloudflare")
	}
}

func TestPublishingNetlifyCheckThatGetsNoAnswerNamesNoUpload(t *testing.T) {
	const siteID = "c687c18f-5689-4564-b909-48e7fd5dc409"
	answerSite := func(w http.ResponseWriter) {
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"site","ssl_url":"https://site.netlify.app"}`, siteID)
	}
	const unreachable = "Netlify can't be reached right now or gave an answer that Sill can't use. Try again in a few minutes."
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter)
		want   string
	}{
		{"server error", func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }, unreachable},
		{"not JSON", func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, "<html>") }, unreachable},
		{"rate limit", func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) }, "Netlify allows no more requests right now. Try again in a few minutes."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := answerSite
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w) }))
			defer server.Close()
			target, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			host := deploy.NewNetlifyHost(&http.Client{Transport: netlifyTransport{target}})
			host.Wait = func(context.Context, time.Duration) error { return nil }
			app, _ := newApp(t, func(d *httpapi.Deps) { d.PublishingHosts = map[string]deploy.Host{"netlify": host} })
			status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, fmt.Sprintf(`{"kind":"netlify","key":"fixture-key","project":%q}`, siteID))
			if status != 200 {
				t.Fatalf("connect = %d %s", status, body)
			}
			version := quotedHostVersion(dataOf[deploy.HostConnection](t, body).Version)
			answer = tc.answer

			for path, call := range map[string]func() (int, []byte){
				"/test": func() (int, []byte) {
					return request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, `{"kind":"netlify","key":"fixture-key"}`)
				},
				"/connection/test": func() (int, []byte) {
					return request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, "")
				},
				"/connection/replace-key": func() (int, []byte) {
					return requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement"}`, version)
				},
			} {
				status, body := call()
				var problem struct {
					Detail string `json:"detail"`
					Field  string `json:"field"`
				}
				if err := json.Unmarshal(body, &problem); err != nil {
					t.Fatal(err)
				}
				if status != 422 || problem.Detail != tc.want || problem.Field != "" {
					t.Errorf("POST %s = %d %s, want 422 %q without a field", path, status, body, tc.want)
				}
			}
		})
	}
}
