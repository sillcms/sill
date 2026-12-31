package deploy_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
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
	t                *testing.T
	server           *httptest.Server
	requests         []*http.Request
	bodies           map[*http.Request][]byte
	assets           map[string][]byte
	manifest         map[string]string
	redirects        string
	projectPages     map[int]string
	productionBranch string
}

type cloudflareOperation struct {
	Method         string
	Path           string
	Parameters     []map[string]any
	Request        map[string]any
	RequestContent string
	TokenGroups    []string
}

// cloudflareStandInKeys gives the write key and the read-only key the token
// groups Cloudflare's description uses. An operation accepts a key when their
// groups intersect.
var cloudflareStandInKeys = map[string][]string{
	"cf-test-token": {"Pages Write"},
	"cf-read-token": {"Pages Read"},
}

// wranglerUploadJWT is only a shape-valid direct-upload token for the stand-in;
// its payload allows 20,000 files and never expires in a test run.
const wranglerUploadJWT = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJtYXhfZmlsZV9jb3VudF9hbGxvd2VkIjoyMDAwMCwiZXhwIjo0MTAyNDQ0ODAwfQ.x"

func newCloudflareStandIn(t *testing.T) *cloudflareStandIn {
	t.Helper()
	s := &cloudflareStandIn{t: t, bodies: map[*http.Request][]byte{}, assets: map[string][]byte{}, manifest: map[string]string{}}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *cloudflareStandIn) branch() string {
	if s.productionBranch == "" {
		return "main"
	}
	return s.productionBranch
}

func (s *cloudflareStandIn) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/site/") {
		s.serveUploadedSite(w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.t.Errorf("read request body: %v", err)
		http.Error(w, "bad test request", 591)
		return
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.requests = append(s.requests, r)
	s.bodies[r] = body
	if err := s.check(r); err != nil {
		s.t.Errorf("stand-in refused undocumented Cloudflare request: %v", err)
		http.Error(w, "undocumented request", 592)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	assetUpload := strings.HasPrefix(r.URL.Path, "/client/v4/pages/assets/")
	if assetUpload && r.Header.Get("Authorization") != "Bearer "+wranglerUploadJWT {
		s.t.Errorf("asset upload authorization = %q, want the upload JWT", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"success":false,"errors":[],"messages":[],"result":null}`)
		return
	}
	if !assetUpload && !s.permitted(r) {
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
		answer := `{"success":true,"errors":[],"messages":[],"result":[{"id":"project-id-one","name":"site-one","subdomain":"site-one.pages.dev","production_branch":"main"}],"result_info":{"page":1,"per_page":10,"count":1,"total_count":1,"total_pages":1}}`
		if s.projectPages != nil {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var ok bool
			answer, ok = s.projectPages[page]
			if !ok {
				s.t.Errorf("stand-in has no project page %d", page)
				http.Error(w, "no project page", 590)
				return
			}
		}
		_, _ = fmt.Fprint(w, answer)
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one":
		_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"project-id-one","name":"site-one","subdomain":"site-one.pages.dev","production_branch":%q,"deployment_configs":{"production":{},"preview":{}}}}`, s.branch())
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-two":
		// No real missing-project answer is recorded; the client keys only on the status.
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"success":false,"errors":[],"messages":[],"result":null}`)
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/upload-token":
		_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":{"jwt":%q}}`, wranglerUploadJWT)
	case "POST /client/v4/pages/assets/check-missing":
		var request struct {
			Hashes []string `json:"hashes"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			s.t.Errorf("decode check-missing body: %v", err)
		}
		answer, _ := json.Marshal(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": request.Hashes})
		_, _ = w.Write(answer)
	case "POST /client/v4/pages/assets/upload":
		var files []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(body, &files); err != nil {
			s.t.Errorf("decode asset upload body: %v", err)
		}
		for _, file := range files {
			contents, err := base64.StdEncoding.DecodeString(file.Value)
			if err != nil {
				s.t.Errorf("asset %s is not base64: %v", file.Key, err)
				continue
			}
			s.assets[file.Key] = contents
		}
		_, _ = fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":null}`)
	case "POST /client/v4/pages/assets/upsert-hashes":
		_, _ = fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":null}`)
	case "POST /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/deployments":
		manifest, branch, redirects, err := wranglerDeployment(body, r.Header.Get("Content-Type"))
		if err != nil {
			s.t.Errorf("read deployment manifest: %v", err)
		}
		environment := "preview"
		if branch == "" || branch == s.branch() {
			environment = "production"
			if err == nil {
				s.manifest, s.redirects = manifest, redirects
			}
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"deployment-one","project_name":"site-one","url":"https://abc.site-one.pages.dev","environment":%q,"production_branch":%q,"aliases":["https://abc.site-one.pages.dev"]}}`, environment, s.branch())
	case "GET /client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/deployments/deployment-one":
		_, _ = fmt.Fprint(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"deployment-one","url":"https://abc.site-one.pages.dev","aliases":["https://abc.site-one.pages.dev"],"latest_stage":{"name":"deploy","status":"success"}}}`)
	default:
		s.t.Errorf("stand-in has no recorded answer for %s %s", r.Method, r.URL.Path)
		http.Error(w, "no recorded answer", 590)
	}
}

func (s *cloudflareStandIn) permitted(r *http.Request) bool {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	keyGroups, ok := cloudflareStandInKeys[token]
	if !ok {
		return false
	}
	ops, err := cloudflareOperations()
	if err != nil {
		s.t.Errorf("read Cloudflare operations: %v", err)
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/client/v4")
	for _, op := range ops {
		if op.Method != r.Method {
			continue
		}
		if _, ok := matchCloudflarePath(op.Path, path); !ok {
			continue
		}
		for _, keyGroup := range keyGroups {
			for _, operationGroup := range op.TokenGroups {
				if keyGroup == operationGroup {
					return true
				}
			}
		}
		return false
	}
	return false
}

func (s *cloudflareStandIn) serveUploadedSite(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/site")
	if name == "/" {
		name = "/index.html"
	}
	contents, ok := s.assets[s.manifest[name]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(contents)
}

func wranglerDeployment(body []byte, contentType string) (map[string]string, string, string, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", "", err
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var manifest map[string]string
	branch, redirects := "", ""
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			if manifest == nil {
				return nil, "", "", errors.New("multipart body has no manifest field")
			}
			return manifest, branch, redirects, nil
		}
		if err != nil {
			return nil, "", "", err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, "", "", err
		}
		switch part.FormName() {
		case "manifest":
			if err := json.Unmarshal(data, &manifest); err != nil {
				return nil, "", "", err
			}
		case "branch":
			branch = string(data)
		case "_redirects":
			redirects = string(data)
		}
	}
}

func (s *cloudflareStandIn) check(r *http.Request) error {
	if strings.HasPrefix(r.URL.Path, "/client/v4/pages/assets/") {
		return validateWranglerAssetRequest(r)
	}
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
			TokenGroups []string         `json:"x-api-token-group"`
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
			out := cloudflareOperation{Method: strings.ToUpper(method), Path: path, Parameters: op.Parameters, TokenGroups: op.TokenGroups}
			if schema, ok := op.RequestBody.Content["application/json"]; ok {
				out.Request, out.RequestContent = schema.Schema, "application/json"
			}
			if schema, ok := op.RequestBody.Content["multipart/form-data"]; ok {
				out.Request, out.RequestContent = schema.Schema, "multipart/form-data"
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
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != op.RequestContent {
		return fmt.Errorf("content type %q, want %s", r.Header.Get("Content-Type"), op.RequestContent)
	}
	if mediaType == "multipart/form-data" {
		return validateCloudflareMultipart(r.Body, params["boundary"], op.Request)
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return fmt.Errorf("request body is not a JSON object: %w", err)
	}
	return validateCloudflareObject("body", body, op.Request)
}

func validateCloudflareMultipart(body io.Reader, boundary string, schema map[string]any) error {
	if boundary == "" {
		return errors.New("multipart body has no boundary")
	}
	props, _ := schema["properties"].(map[string]any)
	reader := multipart.NewReader(body, boundary)
	seen := map[string]bool{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("multipart body: %w", err)
		}
		name := part.FormName()
		field, ok := props[name]
		if !ok {
			return fmt.Errorf("unknown multipart field %s", name)
		}
		seen[name] = true
		data, err := io.ReadAll(part)
		if err != nil {
			return fmt.Errorf("read multipart field %s: %w", name, err)
		}
		fieldSchema, _ := field.(map[string]any)
		if fieldSchema["type"] != "string" {
			return fmt.Errorf("multipart field %s schema is %v, want string", name, fieldSchema["type"])
		}
		if name == "manifest" {
			var manifest map[string]string
			if err := json.Unmarshal(data, &manifest); err != nil {
				return fmt.Errorf("manifest is not a JSON object: %w", err)
			}
			for path, hash := range manifest {
				if !strings.HasPrefix(path, "/") {
					return fmt.Errorf("manifest path %q does not start with /", path)
				}
				if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(hash) {
					return fmt.Errorf("manifest hash for %s is not 32 lowercase hex characters", path)
				}
			}
		}
	}
	requiredList, _ := schema["required"].([]any)
	for _, required := range requiredList {
		field, _ := required.(string)
		if !seen[field] {
			return fmt.Errorf("missing required multipart field %s", field)
		}
	}
	return nil
}

// validateWranglerAssetRequest checks the three upload paths Wrangler owns;
// they are absent from Cloudflare's published OpenAPI description. The shapes
// are the ones recorded in testdata/wrangler-pages-upload-requests.json.
func validateWranglerAssetRequest(r *http.Request) error {
	if r.Method != http.MethodPost {
		return fmt.Errorf("wrangler asset path %s uses %s, want POST", r.URL.Path, r.Method)
	}
	if r.URL.RawQuery != "" {
		return fmt.Errorf("wrangler asset path %s carries a query", r.URL.Path)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		return fmt.Errorf("wrangler asset content type %q, want application/json", ct)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	switch strings.TrimPrefix(r.URL.Path, "/client/v4") {
	case "/pages/assets/check-missing", "/pages/assets/upsert-hashes":
		var request struct {
			Hashes []string `json:"hashes"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			return fmt.Errorf("wrangler hash request is not an object with hashes: %w", err)
		}
		if len(request.Hashes) == 0 {
			return errors.New("wrangler hash request has no hashes")
		}
		var object map[string]any
		if err := json.Unmarshal(body, &object); err != nil {
			return err
		}
		for field := range object {
			if field != "hashes" {
				return fmt.Errorf("unknown wrangler hash field %s", field)
			}
		}
		for _, hash := range request.Hashes {
			if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(hash) {
				return fmt.Errorf("wrangler asset hash %q is not 32 lowercase hex characters", hash)
			}
		}
		return nil
	case "/pages/assets/upload":
		var files []map[string]any
		if err := json.Unmarshal(body, &files); err != nil {
			return fmt.Errorf("wrangler asset upload is not an array: %w", err)
		}
		if len(files) == 0 {
			return errors.New("wrangler asset upload is empty")
		}
		for i, file := range files {
			for field := range file {
				if field != "key" && field != "value" && field != "metadata" && field != "base64" {
					return fmt.Errorf("unknown wrangler asset field %d.%s", i, field)
				}
			}
			key, keyOK := file["key"].(string)
			value, valueOK := file["value"].(string)
			base64Flag, flagOK := file["base64"].(bool)
			metadata, metadataOK := file["metadata"].(map[string]any)
			contentType, typeOK := metadata["contentType"].(string)
			if !keyOK || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(key) {
				return fmt.Errorf("wrangler asset %d key is not 32 lowercase hex characters", i)
			}
			if !valueOK {
				return fmt.Errorf("wrangler asset %d value is not a string", i)
			}
			if _, err := base64.StdEncoding.DecodeString(value); err != nil {
				return fmt.Errorf("wrangler asset %d value is not base64: %w", i, err)
			}
			if !flagOK || !base64Flag || !metadataOK || !typeOK || contentType == "" || len(metadata) != 1 {
				return fmt.Errorf("wrangler asset %d metadata or base64 flag has the wrong shape", i)
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown wrangler asset path %s", r.URL.Path)
	}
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

func TestCloudflareHostChecksPublishingPermissionWithTheUploadToken(t *testing.T) {
	standin := newCloudflareStandIn(t)
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	writeKey := deploy.HostCredentials{
		Token:     "cf-test-token",
		AccountID: "0123456789abcdef0123456789abcdef",
		Project:   "site-one",
	}
	if err := host.TestPublish(t.Context(), writeKey); err != nil {
		t.Fatalf("TestPublish with the write key: %v", err)
	}

	readKey := writeKey
	readKey.Token = "cf-read-token"
	if _, err := host.Project(t.Context(), readKey); err != nil {
		t.Fatalf("Project with the read key: %v", err)
	}
	if err := host.TestPublish(t.Context(), readKey); !errors.Is(err, deploy.ErrHostKeyRefused) {
		t.Fatalf("TestPublish with the read key = %v, want ErrHostKeyRefused", err)
	}
	var uploadTokens int
	for _, request := range standin.requests {
		if request.URL.Path == "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects/site-one/upload-token" {
			uploadTokens++
		}
	}
	if uploadTokens != 2 {
		t.Fatalf("upload-token requests = %d, want one for each publishing check", uploadTokens)
	}
}

func TestCloudflareHostListsEveryProjectPage(t *testing.T) {
	standin := newCloudflareStandIn(t)
	standin.projectPages = map[int]string{
		1: `{"success":true,"errors":[],"messages":[],"result":[{"id":"project-id-one","name":"site-one","subdomain":"site-one.pages.dev","production_branch":"main"}],"result_info":{"page":1,"per_page":1,"count":1,"total_count":2,"total_pages":2}}`,
		2: `{"success":true,"errors":[],"messages":[],"result":[{"id":"project-id-two","name":"site-two","subdomain":"site-two.pages.dev","production_branch":"main"}],"result_info":{"page":2,"per_page":1,"count":1,"total_count":2,"total_pages":2}}`,
	}
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{Token: "cf-test-token", AccountID: "0123456789abcdef0123456789abcdef"}

	projects, err := host.Projects(t.Context(), creds)
	if err != nil {
		t.Fatalf("Projects: %v", err)
	}
	if len(projects) != 2 || projects[0].Name != "site-one" || projects[1].Name != "site-two" {
		t.Fatalf("Projects = %+v, want site-one from page 1 and site-two from page 2", projects)
	}
	var pages []string
	for _, request := range standin.requests {
		if request.URL.Path == "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects" {
			pages = append(pages, request.URL.Query().Get("page"))
		}
	}
	if strings.Join(pages, ",") != "1,2" {
		t.Fatalf("project list pages = %v, want pages 1 and 2", pages)
	}
}

func TestCloudflareHostProjectPagesStopAtTheUpperBound(t *testing.T) {
	standin := newCloudflareStandIn(t)
	standin.projectPages = map[int]string{}
	for page := 1; page <= 100; page++ {
		standin.projectPages[page] = fmt.Sprintf(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":%d,"per_page":10,"count":0,"total_count":2000,"total_pages":200}}`, page)
	}
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{Token: "cf-test-token", AccountID: "0123456789abcdef0123456789abcdef"}

	projects, err := host.Projects(t.Context(), creds)
	if err != nil {
		t.Fatalf("Projects: %v", err)
	}
	if len(projects) != 0 {
		t.Fatalf("Projects = %+v, want none from the empty pages", projects)
	}
	pages := 0
	last := ""
	for _, request := range standin.requests {
		if request.URL.Path == "/client/v4/accounts/0123456789abcdef0123456789abcdef/pages/projects" {
			pages++
			last = request.URL.Query().Get("page")
		}
	}
	if pages != 100 || last != "100" {
		t.Fatalf("project list stopped after %d pages at %q, want 100 pages ending at page 100", pages, last)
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
		{"missing required field", "POST", "/client/v4/pages/assets/check-missing", "", `{}`, "hashes"},
		{"unknown field", "POST", "/client/v4/pages/assets/check-missing", "", `{"hashes":["0123456789abcdef0123456789abcdef"],"token":"x"}`, "unknown wrangler hash field"},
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

func TestCloudflareHostReportsAMissingProject(t *testing.T) {
	standin := newCloudflareStandIn(t)
	host := deploy.NewCloudflareHost(cloudflareClient(standin.server.URL))
	creds := deploy.HostCredentials{
		Token:     "cf-test-token",
		AccountID: "0123456789abcdef0123456789abcdef",
		Project:   "site-two",
		Branch:    "main",
	}
	project, err := host.Project(t.Context(), creds)
	if !errors.Is(err, deploy.ErrHostProjectMissing) {
		t.Fatalf("Project error = %v, want ErrHostProjectMissing", err)
	}
	if project != (deploy.HostProject{}) {
		t.Errorf("Project project = %+v, want zero", project)
	}
	if len(standin.requests) != 1 || standin.requests[0].Method != http.MethodGet {
		t.Fatalf("requests = %d, want only a project read", len(standin.requests))
	}
}

// The error reaches the server log, and Go's own text for it holds the address.
func TestAnUnreachableCloudflareNamesNoAccount(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	host := deploy.NewCloudflareHost(cloudflareClient(server.URL))

	_, err := host.Project(t.Context(), deploy.HostCredentials{Token: "cf-test-token", AccountID: "0123456789abcdef0123456789abcdef", Project: "site-one"})

	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Project = %v, want the refused connection", err)
	}
	if strings.Contains(err.Error(), "0123456789abcdef") {
		t.Errorf("error names the account: %v", err)
	}
}
