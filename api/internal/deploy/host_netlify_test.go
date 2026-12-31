package deploy_test

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestNetlifyHostAvailable(t *testing.T) {
	host, ok := deploy.DefaultPublishingHosts()["netlify"]
	if !ok || host.Kind() != "netlify" {
		t.Fatal("Netlify is not available as a publishing host")
	}
}

const netlifyTestSite = "c687c18f-5689-4564-b909-48e7fd5dc409"

func netlifyConnectionInput() deploy.HostConnectionInput {
	return deploy.HostConnectionInput{Kind: "netlify", Project: "site", ProjectID: netlifyTestSite}
}

func connectNetlifyTestSite(t *testing.T, connections *deploy.HostConnectionStore) deploy.HostConnection {
	t.Helper()
	connection, err := connections.Connect(t.Context(), netlifyConnectionInput(), "fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

type netlifyStandIn struct {
	mu           sync.Mutex
	beforeSite   func()
	failMethod   string
	failCount    int
	limitPuts    int
	limitSites   func() bool
	beforePut    func()
	paginate     bool
	alwaysFull   bool
	listRequests int
	putPaths     []string
	t            *testing.T
	server       *httptest.Server
	contract     map[string]any
	files        map[string]string
	blobs        map[string]string
	uploads      int
	posts        int
	state        string
	locked       bool
	prevent      bool
	status       int
	reset        string
	beforePost   func()
}

func newNetlifyStandIn(t *testing.T) *netlifyStandIn {
	t.Helper()
	s := &netlifyStandIn{t: t, files: map[string]string{}, blobs: map[string]string{}}
	raw, err := os.ReadFile("testdata/netlify-openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &s.contract); err != nil {
		t.Fatal(err)
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *netlifyStandIn) host() *deploy.NetlifyHost {
	target, err := url.Parse(s.server.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	h := deploy.NewNetlifyHost(&http.Client{Transport: cloudflareRewrite{target: target, base: http.DefaultTransport}})
	h.Wait = func(context.Context, time.Duration) error { return nil }
	h.Now = func() time.Time { return time.Unix(1800000000, 0) }
	return h
}

func (s *netlifyStandIn) resolve(schema map[string]any) map[string]any {
	if ref, ok := schema["$ref"].(string); ok {
		var value any = s.contract
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			value = value.(map[string]any)[part]
		}
		return value.(map[string]any)
	}
	return schema
}

func (s *netlifyStandIn) value(value any, schema map[string]any) error {
	schema = s.resolve(schema)
	switch schema["type"] {
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("expected string")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("expected boolean")
		}
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("expected object")
		}
		props, _ := schema["properties"].(map[string]any)
		if props == nil && schema["additionalProperties"] == nil {
			return nil
		}
		for key, v := range object {
			field, ok := props[key].(map[string]any)
			if !ok {
				field, ok = schema["additionalProperties"].(map[string]any)
			}
			if !ok {
				return fmt.Errorf("unknown field %s", key)
			}
			if err := s.value(v, field); err != nil {
				return err
			}
		}
		required, _ := schema["required"].([]any)
		for _, key := range required {
			if _, ok := object[key.(string)]; !ok {
				return fmt.Errorf("missing field %s", key)
			}
		}
	default:
		return fmt.Errorf("unhandled contract type %v", schema["type"])
	}
	return nil
}

func (s *netlifyStandIn) check(r *http.Request, body []byte) error {
	prefix := s.contract["basePath"].(string)
	if !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return fmt.Errorf("wrong API prefix")
	}
	for path, item := range s.contract["paths"].(map[string]any) {
		pattern := "^" + regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(regexp.QuoteMeta(path), "[^/]+") + "$"
		// The file parameter is the rest of the path, including nested directories.
		pattern = strings.ReplaceAll(pattern, `\[^/]+`, "[^/]+")
		if strings.HasSuffix(path, "/{path}") {
			pattern = "^/deploys/[^/]+/files/.+$"
		}
		if !regexp.MustCompile(pattern).MatchString(strings.TrimPrefix(r.URL.Path, prefix)) {
			continue
		}
		item := item.(map[string]any)
		op, ok := item[strings.ToLower(r.Method)].(map[string]any)
		if !ok {
			continue
		}
		params, _ := item["parameters"].([]any)
		own, _ := op["parameters"].([]any)
		params = append(append([]any{}, params...), own...)
		query := map[string]bool{}
		hasBody := false
		for _, p := range params {
			p := s.resolve(p.(map[string]any))
			name, _ := p["name"].(string)
			switch p["in"] {
			case "query":
				query[name] = true
				if v := r.URL.Query().Get(name); v != "" && p["type"] == "integer" {
					if _, err := strconv.Atoi(v); err != nil {
						return err
					}
				}
			case "body":
				hasBody = true
				schema := s.resolve(p["schema"].(map[string]any))
				if schema["format"] == "binary" {
					if r.Header.Get("Content-Type") != "application/octet-stream" {
						return fmt.Errorf("wrong binary content type")
					}
				} else {
					if r.Header.Get("Content-Type") != "application/json" {
						return fmt.Errorf("wrong JSON content type")
					}
					var value any
					if err := json.Unmarshal(body, &value); err != nil {
						return err
					}
					if err := s.value(value, schema); err != nil {
						return err
					}
				}
			}
		}
		for name := range r.URL.Query() {
			if !query[name] {
				return fmt.Errorf("unknown query %s", name)
			}
		}
		if !hasBody && len(body) != 0 {
			return fmt.Errorf("unexpected body")
		}
		return nil
	}
	return fmt.Errorf("undocumented method or path %s %s", r.Method, r.URL.Path)
}

func (s *netlifyStandIn) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.t.Error(err)
		return
	}
	if err := s.check(r, body); err != nil {
		s.t.Errorf("stand-in refused request: %v", err)
		w.WriteHeader(592)
		return
	}
	if r.Header.Get("User-Agent") != "Sill" {
		s.t.Error("missing neutral User-Agent")
	}
	if r.Header.Get("Authorization") != "Bearer fixture-key" {
		raw, err := os.ReadFile("testdata/netlify-bad.body")
		if err != nil {
			s.t.Error(err)
		}
		w.WriteHeader(401)
		_, _ = w.Write(raw)
		return
	}
	if s.status != 0 {
		w.Header().Set("X-RateLimit-Reset", s.reset)
		w.WriteHeader(s.status)
		return
	}
	if r.Method == s.failMethod && s.failCount > 0 {
		s.failCount--
		w.WriteHeader(503)
		return
	}
	if r.Method == http.MethodPut {
		if s.limitPuts > 0 {
			s.limitPuts--
			w.Header().Set("X-RateLimit-Reset", s.reset)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if s.beforePut != nil {
			s.beforePut()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v1/sites":
		s.listRequests++
		if (s.paginate && r.URL.Query().Get("page") == "1") || s.alwaysFull {
			_, _ = fmt.Fprint(w, `[{"id":"`+netlifyTestSite+`","name":"example","ssl_url":"https://example.netlify.app"}`)
			for range 99 {
				_, _ = fmt.Fprint(w, `,{"id":"`+netlifyTestSite+`","name":"example","ssl_url":"https://example.netlify.app"}`)
			}
			_, _ = fmt.Fprint(w, `]`)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"id":%q,"name":"example","ssl_url":"https://example.netlify.app"}]`, netlifyTestSite)
	case r.URL.Path == "/api/v1/sites/"+netlifyTestSite:
		if s.limitSites != nil && s.limitSites() {
			w.Header().Set("X-RateLimit-Reset", s.reset)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if s.beforeSite != nil {
			s.beforeSite()
		}
		id := "deploy-1"
		if s.locked {
			id = "old-deploy"
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"example","custom_domain":"example.org","prevent_non_git_prod_deploys":%t,"published_deploy":{"id":%q}}`, netlifyTestSite, s.prevent, id)
	case r.Method == http.MethodPost:
		s.posts++
		if s.beforePost != nil {
			s.beforePost()
		}
		var request struct {
			Files map[string]string `json:"files"`
			Async bool              `json:"async"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			s.t.Error(err)
		}
		if !request.Async {
			s.t.Error("deploy must be asynchronous")
		}
		s.files = request.Files
		_, _ = fmt.Fprint(w, `{"id":"deploy-1","state":"preparing"}`)
	case r.Method == http.MethodPut:
		s.uploads++
		s.putPaths = append(s.putPaths, strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/deploys/deploy-1/files/"))
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/deploys/deploy-1/files/")
		digest := fmt.Sprintf("%x", sha1.Sum(body))
		if s.files["/"+path] != digest {
			s.t.Errorf("file %s digest differs from manifest", path)
		}
		s.blobs[digest] = string(body)
		_, _ = fmt.Fprint(w, `{}`)
	default:
		required := []string{}
		seen := map[string]bool{}
		for _, digest := range s.files {
			if _, ok := s.blobs[digest]; !ok && !seen[digest] {
				required = append(required, digest)
				seen[digest] = true
			}
		}
		state := "ready"
		if len(required) > 0 {
			state = "prepared"
		}
		if s.state != "" {
			state = s.state
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"id": "deploy-1", "state": state, "required": required}); err != nil {
			s.t.Error(err)
		}
	}
}

func TestNetlifyStandInRefusesUndocumentedRequests(t *testing.T) {
	s := newNetlifyStandIn(t)
	for _, tc := range []struct {
		name, method, path, query, body, want string
	}{
		{name: "unknown path", method: "GET", path: "/api/v1/unknown", want: "undocumented method or path"},
		{name: "unknown query", method: "GET", path: "/api/v1/sites", query: "token=x", want: "unknown query token"},
		{name: "unknown field", method: "POST", path: "/api/v1/sites/" + netlifyTestSite + "/deploys", body: `{"files":{},"async":true,"extra":true}`, want: "unknown field extra"},
		{name: "unexpected body", method: "GET", path: "/api/v1/sites", body: `{}`, want: "unexpected body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := "http://netlify.test" + tc.path
			if tc.query != "" {
				u += "?" + tc.query
			}
			req, err := http.NewRequest(tc.method, u, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.body != "" && tc.method == "POST" {
				req.Header.Set("Content-Type", "application/json")
			}
			err = s.check(req, []byte(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("check = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNetlifyHostConnection(t *testing.T) {
	s := newNetlifyStandIn(t)
	h := s.host()
	c := deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite, Project: "name-is-not-an-id"}
	p, err := h.Project(t.Context(), c)
	if err != nil || p.Name != "example" || p.Address != "https://example.org" {
		t.Fatalf("Project = %+v, %v", p, err)
	}
	projects, err := h.Projects(t.Context(), c)
	if err != nil || len(projects) != 1 || projects[0].ID != netlifyTestSite {
		t.Fatalf("Projects = %+v, %v", projects, err)
	}
	if err := h.TestPublish(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	s.prevent = true
	if err := h.TestPublish(t.Context(), c); err == nil || err.Error() != "netlify site prevents api production deploys" {
		t.Fatalf("restricted site = %v", err)
	}
	c.Token = "refused"
	if _, err := h.Project(t.Context(), c); !errors.Is(err, deploy.ErrHostKeyRefused) {
		t.Fatalf("refused key = %v", err)
	}
	if s.posts != 0 {
		t.Fatal("connection test created a deploy")
	}
}

func TestNetlifyProjectsFollowsPages(t *testing.T) {
	s := newNetlifyStandIn(t)
	s.paginate = true
	projects, err := s.host().Projects(t.Context(), deploy.HostCredentials{Token: "fixture-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 101 {
		t.Fatalf("projects = %d, want 101 from a full page and a short page", len(projects))
	}
}

func TestNetlifyProjectPagesStopAtTheUpperBound(t *testing.T) {
	s := newNetlifyStandIn(t)
	s.alwaysFull = true
	projects, err := s.host().Projects(t.Context(), deploy.HostCredentials{Token: "fixture-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 10000 || s.listRequests != 100 {
		t.Fatalf("projects = %d from %d pages, want 10,000 from the 100-page upper bound", len(projects), s.listRequests)
	}
}

func TestNetlifyFailuresHideKeyAndAddress(t *testing.T) {
	s := newNetlifyStandIn(t)
	h := s.host()
	secret := "secret-netlify-key"
	_, err := h.Project(t.Context(), deploy.HostCredentials{Token: secret, ProjectID: netlifyTestSite})
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), s.server.URL) {
		t.Fatalf("refused key error = %v", err)
	}

	s.status = 500
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("home"), 0600); err != nil {
		t.Fatal(err)
	}
	err = h.Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir)
	if err == nil || strings.Contains(err.Error(), "fixture-key") || strings.Contains(err.Error(), s.server.URL) || strings.Contains(err.Error(), netlifyTestSite) {
		t.Fatalf("upload error = %v", err)
	}
}

func TestNetlifyRedirectDoesNotCarryKey(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-netlify-key" {
			t.Error("redirect test did not start with the key")
		}
		http.Redirect(w, r, other.URL+"/landing", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	target, err := url.Parse(redirector.URL)
	if err != nil {
		t.Fatal(err)
	}
	h := deploy.NewNetlifyHost(&http.Client{Transport: cloudflareRewrite{target: target, base: http.DefaultTransport}})
	h.Wait = func(context.Context, time.Duration) error { return nil }
	_, err = h.Projects(t.Context(), deploy.HostCredentials{Token: "secret-netlify-key"})
	if err == nil || hits.Load() != 0 || strings.Contains(err.Error(), "secret-netlify-key") || strings.Contains(err.Error(), other.URL) {
		t.Fatalf("redirect = %v, hits %d", err, hits.Load())
	}
}

func TestNetlifyUpload(t *testing.T) {
	s := newNetlifyStandIn(t)
	h := s.host()
	dir := t.TempDir()
	input := map[string]string{
		"index.html":             "home",
		"nested/עברית page.html": "nested",
		"page.html":              "page",
		"same.html":              "page",
		"_headers":               "/*\n  X-Test: yes\n",
		"_redirects": "# managed\n" +
			"/old /new 307\n" +
			"/same /same 301\n" +
			"/x /x/ 301\n" +
			"/x/* /x/:splat/ 301\n" +
			"/x/* /x/:splat 301\n" +
			"/עברית /חדש 301\n" +
			"/חדש /%D7%97%D7%93%D7%A9/ 301\n" +
			"/%d7%97/ /%D7%97 301\n" +
			"/100%2/ /target%/ 301\n" +
			"# Import fallbacks: only where this build has no page or file at the source.\n" +
			"/missing /page 301\n",
	}
	for path, body := range input {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	creds := deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}
	if err := h.Upload(t.Context(), creds, dir); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"/index.html":             "home",
		"/nested/עברית page.html": "nested",
		"/page.html":              "page",
		"/same.html":              "page",
		"/_headers":               "/*\n  X-Test: yes\n",
		"/_redirects": "# managed\n" +
			"/old /new 302!\n" +
			"/%D7%A2%D7%91%D7%A8%D7%99%D7%AA /%D7%97%D7%93%D7%A9 301!\n" +
			"/100%252/ /target%25/ 301!\n" +
			"# Import fallbacks: only where this build has no page or file at the source.\n" +
			"/missing /page 301\n",
	}
	for path, want := range expected {
		if got := s.blobs[s.files[path]]; got != want {
			t.Errorf("uploaded %s = %q, want %q", path, got, want)
		}
	}
	if s.uploads != 5 {
		t.Fatalf("uploads=%d, want five distinct digests", s.uploads)
	}
	escaped := "nested/%D7%A2%D7%91%D7%A8%D7%99%D7%AA%20page.html"
	if len(s.putPaths) == 0 || !strings.Contains(strings.Join(s.putPaths, "\n"), escaped) {
		t.Fatalf("escaped upload paths = %q, want %q", s.putPaths, escaped)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "_redirects"))
	if err != nil || string(raw) != input["_redirects"] {
		t.Fatal("build redirects changed")
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "page.html")); err != nil {
		t.Fatal(err)
	}
	if err := h.Upload(t.Context(), creds, dir); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 6 || s.blobs[s.files["/index.html"]] != "updated" {
		t.Fatalf("changed page uploads=%d", s.uploads)
	}
	if _, ok := s.files["/page.html"]; ok {
		t.Fatal("deleted page remains online")
	}
}

func TestNetlifyPagesPublisher(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	connectNetlifyTestSite(t, connections)
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	if err := p.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatal(err)
	}
	c, err := connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c.LastPublishedAt == nil || !c.AutoPublish || !c.FirstPublishDone || s.blobs[s.files["/index.html"]] != "home" {
		t.Fatalf("publish not recorded: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(output, "pages-upload.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Netlify wrote Cloudflare state")
	}
}

func TestNetlifyPublisherRecordsARefusedKey(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	if err := connections.ReplaceToken(t.Context(), c.ID, c.Version, c.Restored, "refused-netlify-key"); err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	err = p.Publish(t.Context(), manualPublish(t, connections))
	if !errors.Is(err, deploy.ErrHostKeyRefused) {
		t.Fatalf("publish with a refused key = %v", err)
	}
	if strings.Contains(err.Error(), "refused-netlify-key") {
		t.Fatal("publish error contains the key")
	}
	c, err = connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c.LastFailureReason != "Netlify refused the API key." {
		t.Fatalf("failure reason = %q, want the Netlify key refusal", c.LastFailureReason)
	}
	if s.posts != 0 {
		t.Fatal("refused key created a deploy")
	}
}

func TestNetlifyWorkerRateLimit(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	if err := connections.RecordPublishSuccess(t.Context(), c.ID, false, true); err != nil {
		t.Fatal(err)
	}
	output, web := t.TempDir(), t.TempDir()
	script := writeStaticBuildScript(t, web, `mkdir -p "$ASTRO_OUT_DIR"
printf 'home' > "$ASTRO_OUT_DIR/index.html"`)
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	worker := deploy.NewWorker(pool, deploy.Settings{}, staticTestPublisher(pool, output, web, script), p)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if err := deploy.RecordTagsTx(t.Context(), tx, []string{"site"}); err != nil {
			return err
		}
		return deploy.RecordChangeTx(t.Context(), tx, deploy.Change{Kind: deploy.KindRepublish, Summary: "Keep this change"})
	}); err != nil {
		t.Fatal(err)
	}
	s.status = 429
	err = worker.Work(t.Context(), staticJob("content_changed"))
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration != 15*time.Minute {
		t.Fatalf("rate limit = %v, want 15 minute snooze", err)
	}
	var pending int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pending_publish_changes WHERE summary = 'Keep this change'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatal("rate limit lost the change")
	}
	s.status = 0
	if err := worker.Work(t.Context(), staticJob("content_changed")); err != nil {
		t.Fatal(err)
	}
	if s.blobs[s.files["/index.html"]] != "home" {
		t.Fatal("rescheduled worker did not publish")
	}
}

func TestNetlifyDeferredJobAllowsManualPublish(t *testing.T) {
	pool := testdb.Open(t)
	jobs := testdb.Jobs(t, pool)
	notifier := deploy.NewNotifier(jobs, deploy.Settings{})
	deferred, err := jobs.Insert(t.Context(), deploy.StaticDeployArgs{Reason: "content_changed"}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return notifier.TriggerTx(t.Context(), tx, deploy.Change{Summary: "Publish now"})
	}); err != nil {
		t.Fatal(err)
	}
	job, err := jobs.JobGet(t.Context(), deferred.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != rivertype.JobStateAvailable {
		t.Fatalf("manual publish is %s until %s, want available", job.State, job.ScheduledAt)
	}
}

func TestNetlifyUploadFailures(t *testing.T) {
	for _, tc := range []struct {
		name, state     string
		status          int
		reset           string
		locked, timeout bool
		file            string
		want            string
		delay           time.Duration
	}{
		{name: "error", state: "error", want: "netlify upload failed"},
		{name: "locked", locked: true, want: "netlify published deploy differs"},
		{name: "timeout", state: "preparing", timeout: true, want: "netlify upload timed out"},
		{name: "rate default", status: 429, want: "netlify rate limited", delay: 15 * time.Minute},
		{name: "rate reset", status: 429, reset: "1800000120", delay: 2 * time.Minute},
		{name: "rate minimum", status: 429, reset: "1799999999", delay: time.Minute},
		{name: "rate maximum", status: 429, reset: "1800099999", delay: time.Hour},
		{name: "missing", status: 404, want: "the host project does not exist"},
		{name: "fragment path", file: "a#b.html", want: "netlify cannot upload file paths containing # or ?"},
		{name: "query path", file: "a?b.html", want: "netlify cannot upload file paths containing # or ?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newNetlifyStandIn(t)
			h := s.host()
			s.state = tc.state
			s.status = tc.status
			s.reset = tc.reset
			s.locked = tc.locked
			if tc.timeout {
				h.Wait = func(context.Context, time.Duration) error { return context.DeadlineExceeded }
			}
			dir := t.TempDir()
			file := tc.file
			if file == "" {
				file = "index.html"
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte("home"), 0600); err != nil {
				t.Fatal(err)
			}
			err := h.Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir)
			if err == nil || tc.want != "" && err.Error() != tc.want {
				t.Fatalf("Upload = %v, want %q", err, tc.want)
			}
			if tc.delay != 0 {
				var limited *deploy.NetlifyRateLimit
				if !errors.As(err, &limited) || limited.After != tc.delay {
					t.Fatalf("delay = %v, want %s", err, tc.delay)
				}
			}
			if tc.file != "" && s.posts != 0 {
				t.Fatal("invalid path created a deploy")
			}
		})
	}
}

// Netlify allows 500 requests a minute, fewer than a large first publish needs.
func TestNetlifyUploadWaitsForTheNextMinute(t *testing.T) {
	stand := newNetlifyStandIn(t)
	stand.limitPuts, stand.reset = 1, "1800000030"
	host := stand.host()
	var waited atomic.Int64
	host.Wait = func(_ context.Context, d time.Duration) error {
		if d >= 30*time.Second {
			waited.Add(1)
		}
		return nil
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if waited.Load() != 1 || stand.uploads != 1 || stand.posts != 1 {
		t.Fatalf("waits until the reset = %d, uploads = %d, deploys = %d; want 1 of each", waited.Load(), stand.uploads, stand.posts)
	}
}

func TestNetlifyUploadWaitsForTheNextMinuteWhenItReadsTheSite(t *testing.T) {
	for name, limited := range map[string]func(uploads int) bool{
		"before the deploy": func(uploads int) bool { return uploads == 0 },
		"after the deploy":  func(uploads int) bool { return uploads > 0 },
	} {
		t.Run(name, func(t *testing.T) {
			stand := newNetlifyStandIn(t)
			stand.reset = "1800000030"
			answered := false
			stand.limitSites = func() bool {
				if answered || !limited(stand.uploads) {
					return false
				}
				answered = true
				return true
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("home"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := stand.host().Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir); err != nil {
				t.Fatalf("Upload: %v", err)
			}
			if !answered || stand.posts != 1 {
				t.Fatalf("limit answered = %v, deploys = %d; want the limit once and one deploy", answered, stand.posts)
			}
		})
	}
}

func TestNetlifyUploadStopsAtADistantReset(t *testing.T) {
	stand := newNetlifyStandIn(t)
	stand.limitPuts, stand.reset = 1, "1800001800"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := stand.host().Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir)
	var limited *deploy.NetlifyRateLimit
	if !errors.As(err, &limited) || limited.After != 30*time.Minute {
		t.Fatalf("Upload error = %v, want a rate limit of 30 minutes", err)
	}
}

func TestNetlifyUploadKeepsNoCopyOfTheWholeSite(t *testing.T) {
	stand := newNetlifyStandIn(t)
	temp, dir := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)
	most := 0
	stand.beforePut = func() {
		copies, err := filepath.Glob(filepath.Join(temp, "sill-netlify-*", "*"))
		if err != nil {
			t.Error(err)
		}
		most = max(most, len(copies))
	}
	for i := range 12 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.html", i)), fmt.Appendf(nil, "page %d", i), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := stand.host().Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if most == 0 || most > 3 {
		t.Fatalf("temporary copies during the upload = %d, want 1 to 3", most)
	}
}

func TestNetlifyConnectionChangesDuringWait(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprint(replace), func(t *testing.T) {
			pool := testdb.Open(t)
			s := newNetlifyStandIn(t)
			h := s.host()
			connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
			if err != nil {
				t.Fatal(err)
			}
			in := netlifyConnectionInput()
			if _, err := connections.Connect(t.Context(), in, "fixture-key"); err != nil {
				t.Fatal(err)
			}
			output := t.TempDir()
			writeCurrentBuild(t, output, map[string]string{"index.html": "home"})
			p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: h}
			if err := p.Publish(t.Context(), manualPublish(t, connections)); err != nil {
				t.Fatal(err)
			}
			event := manualPublish(t, connections)
			h.Wait = func(ctx context.Context, d time.Duration) error {
				if d != 20*time.Second {
					t.Errorf("deploy spacing=%s, want 20s", d)
				}
				c, err := connections.Connection(ctx)
				if err != nil {
					return err
				}
				if err := connections.Disconnect(ctx, c.ID, c.Version, c.Restored); err != nil {
					return err
				}
				if replace {
					_, err = connections.Connect(ctx, in, "fixture-key")
				}
				return err
			}
			if err := p.Publish(t.Context(), event); !errors.Is(err, deploy.ErrHostConnectionChanged) {
				t.Fatalf("changed connection = %v", err)
			}
			if s.posts != 1 {
				t.Fatal("uploaded after connection changed")
			}
		})
	}
}

func TestNetlifyBuildMutation(t *testing.T) {
	s := newNetlifyStandIn(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "index.html")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	s.beforePost = func() {
		if err := os.WriteFile(path, []byte("after"), 0600); err != nil {
			t.Error(err)
		}
	}
	err := s.host().Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir)
	if err == nil || err.Error() != "netlify build changed during upload" || s.uploads != 0 {
		t.Fatalf("mutated build = %v, uploads=%d", err, s.uploads)
	}
}

func TestNetlifyTransientRequests(t *testing.T) {
	for _, method := range []string{"GET", "PUT", "POST"} {
		t.Run(method, func(t *testing.T) {
			s := newNetlifyStandIn(t)
			s.failMethod = method
			s.failCount = 1
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("home"), 0600); err != nil {
				t.Fatal(err)
			}
			err := s.host().Upload(t.Context(), deploy.HostCredentials{Token: "fixture-key", ProjectID: netlifyTestSite}, dir)
			if method == "POST" {
				if err == nil || s.posts != 0 {
					t.Fatalf("POST was retried: %v", err)
				}
				return
			}
			if err != nil || s.blobs[s.files["/index.html"]] != "home" {
				t.Fatalf("%s retry = %v", method, err)
			}
		})
	}
}

func TestNetlifyConnectionChangeDuringSiteRead(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})
	event := manualPublish(t, connections)
	s.beforeSite = func() {
		if err := connections.Disconnect(t.Context(), c.ID, c.Version, false); err != nil {
			t.Error(err)
		}
	}
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	if err := p.Publish(t.Context(), event); !errors.Is(err, deploy.ErrHostConnectionChanged) {
		t.Fatalf("site-read disconnect = %v", err)
	}
	if s.posts != 0 {
		t.Fatal("created deploy after disconnect")
	}
}

func TestNetlifyAutomaticPublishStopsWhenConnectionIsRemoved(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	if err := connections.RecordPublishSuccess(t.Context(), c.ID, false, true); err != nil {
		t.Fatal(err)
	}
	c, err = connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})
	s.beforeSite = func() {
		if err := connections.Disconnect(t.Context(), c.ID, c.Version, false); err != nil {
			t.Error(err)
		}
	}
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	event := manualPublish(t, connections)
	event.Reason, event.HostConnectionID = "content_changed", nil
	if err := p.Publish(t.Context(), event); err != nil {
		t.Fatalf("automatic publish after disconnect = %v", err)
	}
	if s.posts != 0 {
		t.Fatal("created deploy after disconnect")
	}
}

func TestNetlifyPacingTimeoutIsRecorded(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})

	start := time.Unix(1800000000, 0)
	first := s.host()
	first.Now = func() time.Time { return start }
	publisher := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: first}
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatal(err)
	}

	second := s.host()
	second.Now = func() time.Time { return start.Add(5 * time.Second) }
	second.Wait = func(context.Context, time.Duration) error { return context.DeadlineExceeded }
	publisher.Host = second
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err == nil {
		t.Fatal("paced publish succeeded after its wait failed")
	}
	c, err = connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c.LastFailureReason != "The Netlify upload timed out." {
		t.Fatalf("failure reason = %q, want the Netlify timeout", c.LastFailureReason)
	}
}

func TestNetlifyPacingSurvivesNewClient(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	connectNetlifyTestSite(t, connections)
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})

	start := time.Unix(1800000000, 0)
	first := s.host()
	first.Now = func() time.Time { return start }
	publisher := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: first}
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatal(err)
	}

	second := s.host()
	second.Now = func() time.Time { return start.Add(5 * time.Second) }
	var waited time.Duration
	second.Wait = func(_ context.Context, d time.Duration) error {
		waited += d
		return nil
	}
	publisher.Host = second
	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
		t.Fatal(err)
	}
	if waited != 15*time.Second {
		t.Fatalf("fresh client pacing = %s, want 15s", waited)
	}
}

func TestNetlifyRunRecordsThatItSkippedTheUpload(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	c := connectNetlifyTestSite(t, connections)
	if err := connections.RecordPublishSuccess(t.Context(), c.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if c, err = connections.Connection(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.beforeSite = func() {
		if _, err := connections.UpdateSettings(t.Context(), c.ID, c.Version, false, false, true); err != nil {
			t.Error(err)
		}
		s.beforeSite = nil
	}
	output, web := t.TempDir(), t.TempDir()
	script := writeStaticBuildScript(t, web, `mkdir -p "$ASTRO_OUT_DIR"
printf 'home' > "$ASTRO_OUT_DIR/index.html"`)
	p := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: s.host()}
	worker := deploy.NewWorker(pool, deploy.Settings{}, staticTestPublisher(pool, output, web, script), p)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return deploy.RecordPublicChangeTx(t.Context(), tx, []string{"site"}, deploy.Change{Kind: deploy.KindPublish, Summary: "Updated"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := worker.Work(t.Context(), staticJob("content_changed")); err != nil {
		t.Fatal(err)
	}
	runs, err := deploy.ListRuns(t.Context(), pool, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if s.posts != 0 || len(runs) != 1 || runs[0].Status != "succeeded" || !runs[0].UploadSkipped {
		t.Fatalf("deploys created = %d, runs = %+v, want none and one run that skipped the upload", s.posts, runs)
	}
}

func TestNetlifyPacingCountsFromTheDeploy(t *testing.T) {
	pool := testdb.Open(t)
	s := newNetlifyStandIn(t)
	connections, err := deploy.NewHostConnectionStore(pool, "fixture sealing key")
	if err != nil {
		t.Fatal(err)
	}
	connectNetlifyTestSite(t, connections)
	output := t.TempDir()
	writeCurrentBuild(t, output, map[string]string{"index.html": "home"})

	start := time.Unix(1800000000, 0)
	clock := start
	host := s.host()
	host.Now = func() time.Time { return clock }
	host.Wait = func(_ context.Context, d time.Duration) error {
		clock = clock.Add(d)
		return nil
	}
	// The site is read 15 seconds before the first deploy starts.
	s.beforeSite = func() {
		clock = clock.Add(15 * time.Second)
		s.beforeSite = nil
	}
	var deploys []time.Duration
	s.beforePost = func() { deploys = append(deploys, clock.Sub(start)) }
	publisher := &deploy.PagesPublisher{OutputDir: output, Connections: connections, Host: host}
	for range 2 {
		if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err != nil {
			t.Fatal(err)
		}
	}
	if len(deploys) != 2 || deploys[1]-deploys[0] < 20*time.Second {
		t.Fatalf("deploys started at %v, want 20 seconds between them", deploys)
	}
}
