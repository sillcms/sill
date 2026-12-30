package deploy_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
)

type cloudflareStandIn struct {
	t        *testing.T
	server   *httptest.Server
	requests []*http.Request
}

type cloudflareOperation struct {
	Method     string
	Path       string
	Parameters []map[string]any
	Request    map[string]any
}

func newCloudflareStandIn(t *testing.T) *cloudflareStandIn {
	t.Helper()
	s := &cloudflareStandIn{t: t}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *cloudflareStandIn) serve(w http.ResponseWriter, r *http.Request) {
	s.requests = append(s.requests, r)
	if err := s.check(r); err != nil {
		s.t.Errorf("stand-in refused undocumented Cloudflare request: %v", err)
		http.Error(w, "undocumented request", 592)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer cf-test-token" {
		w.WriteHeader(http.StatusForbidden)
		body, err := os.ReadFile("testdata/cloudflare-token-refused.body")
		if err != nil {
			s.t.Errorf("read recorded Cloudflare refusal: %v", err)
			return
		}
		_, _ = w.Write(body)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects":
		fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":[{"id":"project-id-one","name":"site-one","subdomain":"site-one.pages.dev","production_branch":"main"}],"result_info":{"page":1,"per_page":10,"count":1,"total_count":1,"total_pages":1}}`)
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one":
		fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"project-id-one","name":"site-one","subdomain":"site-one.pages.dev","production_branch":"main"}}`)
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-two":
		// No real missing-project answer is recorded; the client keys only on the status.
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"success":false,"errors":[],"messages":[],"result":null}`)
	case "POST /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects":
		fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"project-id-two","name":"site-two","subdomain":"site-two.pages.dev","production_branch":"main"}}`)
	default:
		s.t.Errorf("stand-in has no recorded answer for %s %s", r.Method, r.URL.Path)
		http.Error(w, "no recorded answer", 590)
	}
}

func (s *cloudflareStandIn) check(r *http.Request) error {
	ops, err := cloudflareOperations()
	if err != nil {
		return err
	}
	path := strings.TrimPrefix(r.URL.Path, "/client/v4")
	if path == r.URL.Path {
		return fmt.Errorf("path %s is outside the documented server prefix /client/v4", r.URL.Path)
	}
	for _, op := range ops {
		if op.Method != r.Method {
			continue
		}
		values, ok := matchCloudflarePath(op.Path, path)
		if !ok {
			continue
		}
		return op.validate(r, values)
	}
	return fmt.Errorf("unknown path or method %s %s", r.Method, path)
}

func cloudflareOperations() ([]cloudflareOperation, error) {
	body, err := os.ReadFile("testdata/cloudflare-pages-openapi.json")
	if err != nil {
		return nil, err
	}
	var fixture struct {
		Paths map[string]map[string]struct {
			Parameters  []map[string]any `json:"parameters"`
			RequestBody struct {
				Required bool `json:"required"`
				Content  map[string]struct {
					Schema map[string]any `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(body, &fixture); err != nil {
		return nil, err
	}
	var ops []cloudflareOperation
	for path, methods := range fixture.Paths {
		for method, op := range methods {
			out := cloudflareOperation{Method: strings.ToUpper(method), Path: path, Parameters: op.Parameters}
			if schema, ok := op.RequestBody.Content["application/json"]; ok {
				out.Request = schema.Schema
			}
			ops = append(ops, out)
		}
	}
	return ops, nil
}

func matchCloudflarePath(pattern, path string) (map[string]string, bool) {
	want := strings.Split(strings.Trim(pattern, "/"), "/")
	got := strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return nil, false
	}
	values := map[string]string{}
	for i := range want {
		if strings.HasPrefix(want[i], "{") {
			values[strings.Trim(want[i], "{}")] = got[i]
			continue
		}
		if want[i] != got[i] {
			return nil, false
		}
	}
	return values, true
}

func (op cloudflareOperation) validate(r *http.Request, pathValues map[string]string) error {
	allowedQuery := map[string]map[string]any{}
	for _, param := range op.Parameters {
		name, _ := param["name"].(string)
		where, _ := param["in"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch where {
		case "path":
			if pathValues[name] == "" && param["required"] == true {
				return fmt.Errorf("missing required path parameter %s", name)
			}
			if err := validateCloudflareScalar(name, pathValues[name], schema); err != nil {
				return err
			}
		case "query":
			allowedQuery[name] = schema
		}
	}
	query := r.URL.Query()
	for name, values := range query {
		schema, ok := allowedQuery[name]
		if !ok {
			return fmt.Errorf("unknown query parameter %s", name)
		}
		if len(values) != 1 {
			return fmt.Errorf("query parameter %s has %d values", name, len(values))
		}
		if err := validateCloudflareScalar(name, values[0], schema); err != nil {
			return err
		}
	}
	for name := range allowedQuery {
		required := false
		for _, param := range op.Parameters {
			if param["name"] == name && param["in"] == "query" {
				required = param["required"] == true
			}
		}
		if required && query.Get(name) == "" {
			return fmt.Errorf("missing required query parameter %s", name)
		}
	}
	if op.Request == nil {
		if r.Body != nil {
			body, _ := io.ReadAll(r.Body)
			if len(body) != 0 {
				return fmt.Errorf("body sent to an operation without a request body")
			}
		}
		return nil
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		return fmt.Errorf("content type %q, want application/json", ct)
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return fmt.Errorf("request body is not a JSON object: %w", err)
	}
	return validateCloudflareObject("body", body, op.Request)
}

func validateCloudflareScalar(name, value string, schema map[string]any) error {
	if schema == nil {
		return nil
	}
	if ref, _ := schema["$ref"].(string); ref != "" {
		schema = cloudflareSchemaRef(ref)
	}
	if schema == nil {
		return nil
	}
	if schema["type"] == "integer" {
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s = %q, want integer", name, value)
		}
		if min, ok := schema["minimum"].(float64); ok && float64(n) < min {
			return fmt.Errorf("%s below minimum", name)
		}
		if max, ok := schema["maximum"].(float64); ok && float64(n) > max {
			return fmt.Errorf("%s above maximum", name)
		}
		return nil
	}
	if pattern, _ := schema["pattern"].(string); pattern != "" {
		matched, err := regexpMatch(pattern, value)
		if err != nil || !matched {
			return fmt.Errorf("%s = %q, want pattern %s", name, value, pattern)
		}
	}
	if max, ok := schema["maxLength"].(float64); ok && len(value) > int(max) {
		return fmt.Errorf("%s over maxLength", name)
	}
	return nil
}

func regexpMatch(pattern, value string) (bool, error) {
	return regexp.MatchString(pattern, value)
}

func cloudflareSchemaRef(ref string) map[string]any {
	body, err := os.ReadFile("testdata/cloudflare-pages-openapi.json")
	if err != nil {
		return nil
	}
	var fixture struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if json.Unmarshal(body, &fixture) != nil {
		return nil
	}
	name := strings.TrimPrefix(ref, "#/components/schemas/")
	return fixture.Components.Schemas[name]
}

func validateCloudflareObject(name string, body map[string]any, schema map[string]any) error {
	props, _ := schema["properties"].(map[string]any)
	for field, value := range body {
		if _, ok := props[field]; !ok {
			return fmt.Errorf("unknown field %s.%s", name, field)
		}
		if err := validateCloudflareValue(name+"."+field, value, props[field].(map[string]any)); err != nil {
			return err
		}
	}
	requiredList, _ := schema["required"].([]any)
	for _, required := range requiredList {
		field, _ := required.(string)
		if _, ok := body[field]; !ok {
			return fmt.Errorf("missing required field %s.%s", name, field)
		}
	}
	return nil
}

func validateCloudflareValue(name string, value any, schema map[string]any) error {
	if ref, _ := schema["$ref"].(string); ref != "" {
		schema = cloudflareSchemaRef(ref)
	}
	switch schema["type"] {
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("%s is %T, want string", name, value)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s is %T, want boolean", name, value)
		}
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is %T, want object", name, value)
		}
		return validateCloudflareObject(name, object, schema)
	}
	return nil
}

type cloudflareRewrite struct {
	target *url.URL
	base   http.RoundTripper
}

func (t cloudflareRewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func cloudflareClient(server string) *http.Client {
	target, err := url.Parse(server)
	if err != nil {
		panic(err)
	}
	return &http.Client{Transport: cloudflareRewrite{target: target, base: http.DefaultTransport}}
}

func TestCloudflareHostChecksKeyAndListsProjects(t *testing.T) {
	standin := newCloudflareStandIn(t)
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{
		Token:     "cf-test-token",
		AccountID: "0123456789abcdef0123456789abcdef",
		Project:   "site-one",
	}
	result, err := host.Test(t.Context(), creds)
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if !result.ProjectReachable {
		t.Error("Test did not report the project reachable")
	}
	projects, err := host.Projects(t.Context(), creds)
	if err != nil {
		t.Fatalf("Projects: %v", err)
	}
	want := []deploy.HostProject{{ID: "project-id-one", Name: "site-one", Address: "https://site-one.pages.dev", ProductionBranch: "main"}}
	if !reflect.DeepEqual(projects, want) {
		t.Errorf("Projects = %+v, want %+v", projects, want)
	}
	if len(standin.requests) < 2 || standin.requests[0].Header.Get("Authorization") != "Bearer cf-test-token" {
		t.Errorf("requests did not carry the bearer token")
	}
}

func TestCloudflareHostRefusedKeyUsesTheRecordedAnswer(t *testing.T) {
	standin := newCloudflareStandIn(t)
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{
		Token:     "cf-wrong-token",
		AccountID: "0123456789abcdef0123456789abcdef",
	}
	_, err := host.Test(t.Context(), creds)
	if !errors.Is(err, deploy.ErrHostKeyRefused) {
		t.Fatalf("Test error = %v, want ErrHostKeyRefused", err)
	}
	if strings.Contains(err.Error(), "cf-wrong-token") || strings.Contains(err.Error(), "Invalid format") {
		t.Errorf("error leaks the token or the raw host answer: %q", err.Error())
	}
}

func TestCloudflareStandInRefusesUndocumentedRequests(t *testing.T) {
	standin := newCloudflareStandIn(t)
	for _, tc := range []struct {
		name    string
		method  string
		path    string
		query   string
		body    string
		wantErr string
	}{
		{"unknown path", "GET", "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/unknown", "", "", "unknown path or method"},
		{"unknown query", "GET", "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects", "token=x", "", "unknown query parameter"},
		{"missing required field", "POST", "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects", "", `{"name":"site-two"}`, "missing required field"},
		{"unknown field", "POST", "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects", "", `{"name":"site-two","production_branch":"main","token":"x"}`, "unknown field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := "http://cloudflare.test" + tc.path
			if tc.query != "" {
				u += "?" + tc.query
			}
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req, err := http.NewRequest(tc.method, u, body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			err = standin.check(req)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("check error = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestCloudflareHostCreatesAMissingProject(t *testing.T) {
	standin := newCloudflareStandIn(t)
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{
		Token:     "cf-test-token",
		AccountID: "0123456789abcdef0123456789abcdef",
		Branch:    "main",
	}
	project, err := host.EnsureProject(t.Context(), creds, "site-two")
	if err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	want := deploy.HostProject{ID: "project-id-two", Name: "site-two", Address: "https://site-two.pages.dev", ProductionBranch: "main"}
	if project != want {
		t.Errorf("EnsureProject = %+v, want %+v", project, want)
	}
	if len(standin.requests) != 2 || standin.requests[0].Method != http.MethodGet || standin.requests[1].Method != http.MethodPost {
		t.Fatalf("requests = %d, want a project read followed by a create", len(standin.requests))
	}
}
