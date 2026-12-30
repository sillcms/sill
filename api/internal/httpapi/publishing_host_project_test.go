package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
)

// standInTransport sends every request for Cloudflare to the stand-in.
type standInTransport struct{ target *url.URL }

func (t standInTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme, clone.URL.Host = t.target.Scheme, t.target.Host
	return http.DefaultTransport.RoundTrip(clone)
}

// cloudflareWithProject is the Cloudflare client against a stand-in whose
// account accepts every key and holds the project "site" under the given id, or
// no project for an empty id.
func cloudflareWithProject(t *testing.T, id string) deploy.Host {
	t.Helper()
	project := fmt.Sprintf(`{"id":%q,"name":"site","subdomain":"site.pages.dev","domains":["site.pages.dev"],"production_branch":"main"}`, id)
	mux := http.NewServeMux()
	for path, result := range map[string]string{
		"/client/v4/accounts/acct-1/pages/projects":                   "[" + project + "]",
		"/client/v4/accounts/acct-1/pages/projects/site":              project,
		"/client/v4/accounts/acct-1/pages/projects/site/upload-token": `{"jwt":"upload-token"}`,
	} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if id == "" && !strings.HasSuffix(r.URL.Path, "/projects") {
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":8000007,"message":"Project not found."}],"messages":[],"result":null}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result_info":{"total_pages":1},"result":%s}`, result)
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return deploy.NewCloudflareHost(&http.Client{Transport: standInTransport{target: target}})
}

func TestAStoredConnectionCheckRefusesAReplacedOrDeletedProject(t *testing.T) {
	const connectionPath = "/api/v1/admin/integrations/publishing/connection"
	for _, tc := range []struct {
		name, method, path, body string
		accepted                 int
	}{
		{"retest", http.MethodPost, connectionPath + "/test", `{}`, http.StatusOK},
		{"turning on", http.MethodPut, connectionPath + "/settings", `{"auto_publish":false,"enabled":true}`, http.StatusOK},
		{"replacing the key", http.MethodPost, connectionPath + "/replace-key", `{"key":"replacement-key"}`, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, project := range []struct {
				id   string
				want int
				says string
			}{
				{"project-id", tc.accepted, ""},
				{"replacement-project-id", http.StatusUnprocessableEntity, "is not the one that was connected; disconnect, then connect again"},
				{"", http.StatusUnprocessableEntity, "no longer exists; create it at the host, then disconnect and connect again"},
			} {
				host := cloudflareWithProject(t, project.id)
				app, pool := newApp(t, func(d *httpapi.Deps) { d.PublishingHosts = map[string]deploy.Host{"cloudflare": host} })
				if _, err := pool.Exec(t.Context(), `DELETE FROM host_connections`); err != nil {
					t.Fatal(err)
				}
				store := mustHostConnectionStore(t, pool)
				connection, err := store.Connect(t.Context(), deploy.HostConnectionInput{
					Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
				}, "good-key")
				if err != nil {
					t.Fatal(err)
				}
				if connection, err = store.UpdateSettings(t.Context(), connection.ID, connection.Version, connection.Restored, false, false); err != nil {
					t.Fatal(err)
				}

				status, body := requestIfMatch(t, app, tc.method, tc.path, adminToken, tc.body, quotedHostVersion(connection.Version))
				if status != project.want {
					t.Errorf("%s with project %q at Cloudflare = %d %s, want %d", tc.name, project.id, status, body, project.want)
				}
				if status != http.StatusUnprocessableEntity {
					continue
				}
				if !strings.Contains(string(body), `"field":"project"`) || !strings.Contains(string(body), project.says) {
					t.Errorf("%s with project %q at Cloudflare = %s, want the project field and %q", tc.name, project.id, body, project.says)
				}
				after, err := store.Connection(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if after.Version != connection.Version {
					t.Errorf("%s with project %q at Cloudflare changed the connection: %+v", tc.name, project.id, after)
				}
			}
		})
	}
}
