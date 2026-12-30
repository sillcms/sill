package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

const cloudflareAPIBase = "https://api.cloudflare.com/client/v4"

// CloudflareHost talks to Cloudflare's account API. Uploads stay with
// Wrangler; this client covers the account and project checks around them.
type CloudflareHost struct {
	http *http.Client
}

// NewCloudflareHost returns a Cloudflare host client. A nil client uses a
// timeout and a redirect policy that never carries the token to another host.
func NewCloudflareHost(client *http.Client) *CloudflareHost {
	if client == nil {
		client = &http.Client{}
	}
	copy := *client
	if copy.Timeout == 0 {
		copy.Timeout = 20 * time.Second
	}
	copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			return errors.New("cloudflare redirected to another host")
		}
		return nil
	}
	return &CloudflareHost{http: &copy}
}

func (h *CloudflareHost) Kind() string { return "cloudflare" }

func (h *CloudflareHost) Test(ctx context.Context, creds HostCredentials) (HostTestResult, error) {
	if _, err := h.projectsPage(ctx, creds, 1); err != nil {
		return HostTestResult{}, err
	}
	if creds.Project == "" {
		return HostTestResult{}, nil
	}
	if _, err := h.project(ctx, creds); err != nil {
		return HostTestResult{}, err
	}
	return HostTestResult{ProjectReachable: true}, nil
}

func (h *CloudflareHost) Projects(ctx context.Context, creds HostCredentials) ([]HostProject, error) {
	projects, err := h.projectsPage(ctx, creds, 1)
	if err != nil {
		return nil, err
	}
	return projects, nil
}

var cloudflareIdentifier = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
var cloudflareProjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func validCloudflareIdentifier(value string) bool {
	return value != "" && len(value) <= 64 && cloudflareIdentifier.MatchString(value)
}

func (h *CloudflareHost) projectsPage(ctx context.Context, creds HostCredentials, page int) ([]HostProject, error) {
	if !validCloudflareIdentifier(creds.AccountID) {
		return nil, errors.New("cloudflare account id is not identifier-shaped")
	}
	query := url.Values{"page": {fmt.Sprint(page)}, "per_page": {"10"}}
	var answer struct {
		Result []struct {
			ID               string   `json:"id"`
			Name             string   `json:"name"`
			Subdomain        string   `json:"subdomain"`
			Domains          []string `json:"domains"`
			ProductionBranch string   `json:"production_branch"`
		} `json:"result"`
	}
	if err := h.get(ctx, creds, "/accounts/"+url.PathEscape(creds.AccountID)+"/pages/projects", query, &answer); err != nil {
		return nil, err
	}
	projects := make([]HostProject, 0, len(answer.Result))
	for _, project := range answer.Result {
		address := "https://" + project.Subdomain
		if len(project.Domains) > 0 {
			address = "https://" + project.Domains[0]
		}
		projects = append(projects, HostProject{
			ID: project.ID, Name: project.Name, Address: address, ProductionBranch: project.ProductionBranch,
		})
	}
	return projects, nil
}

func (h *CloudflareHost) project(ctx context.Context, creds HostCredentials) (HostProject, error) {
	if !validCloudflareIdentifier(creds.AccountID) || !cloudflareProjectName.MatchString(creds.Project) {
		return HostProject{}, errors.New("cloudflare account id or project is not identifier-shaped")
	}
	var answer struct {
		Result cloudflareProject `json:"result"`
	}
	path := "/accounts/" + url.PathEscape(creds.AccountID) + "/pages/projects/" + url.PathEscape(creds.Project)
	if err := h.get(ctx, creds, path, nil, &answer); err != nil {
		if status, ok := errors.AsType[cloudflareStatusError](err); ok && status.code == http.StatusNotFound {
			return HostProject{}, ErrHostProjectMissing
		}
		return HostProject{}, err
	}
	return answer.Result.hostProject(), nil
}

func (h *CloudflareHost) EnsureProject(ctx context.Context, creds HostCredentials, name string) (HostProject, error) {
	if !cloudflareProjectName.MatchString(name) {
		return HostProject{}, errors.New("cloudflare project is not identifier-shaped")
	}
	lookUp := creds
	lookUp.Project = name
	project, err := h.project(ctx, lookUp)
	if err == nil {
		return project, nil
	}
	if !errors.Is(err, ErrHostProjectMissing) {
		return HostProject{}, err
	}
	branch := creds.Branch
	if branch == "" {
		branch = "main"
	}
	body, err := json.Marshal(map[string]string{"name": name, "production_branch": branch})
	if err != nil {
		return HostProject{}, err
	}
	var answer struct {
		Result cloudflareProject `json:"result"`
	}
	path := "/accounts/" + url.PathEscape(creds.AccountID) + "/pages/projects"
	if err := h.post(ctx, creds, path, body, &answer); err != nil {
		return HostProject{}, err
	}
	return answer.Result.hostProject(), nil
}

type cloudflareProject struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Subdomain        string   `json:"subdomain"`
	Domains          []string `json:"domains"`
	ProductionBranch string   `json:"production_branch"`
}

func (p cloudflareProject) hostProject() HostProject {
	address := "https://" + p.Subdomain
	if len(p.Domains) > 0 {
		address = "https://" + p.Domains[0]
	}
	return HostProject{ID: p.ID, Name: p.Name, Address: address, ProductionBranch: p.ProductionBranch}
}

func (h *CloudflareHost) post(ctx context.Context, creds HostCredentials, path string, body []byte, out any) error {
	req, err := cloudflareRequest(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	return h.send(creds, req, out)
}

func (h *CloudflareHost) get(ctx context.Context, creds HostCredentials, path string, query url.Values, out any) error {
	req, err := cloudflareRequest(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return err
	}
	return h.send(creds, req, out)
}

func cloudflareRequest(ctx context.Context, method, path string, query url.Values, body []byte) (*http.Request, error) {
	u, err := url.Parse(cloudflareAPIBase + path)
	if err != nil {
		return nil, err
	}
	if query != nil {
		u.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (h *CloudflareHost) send(creds HostCredentials, req *http.Request, out any) error {
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	resp, err := h.http.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return cloudflareFailure(resp.StatusCode, resp.Body)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("cloudflare answer is not JSON: %w", err)
	}
	return nil
}

type cloudflareStatusError struct{ code int }

func (e cloudflareStatusError) Error() string { return fmt.Sprintf("cloudflare answered %d", e.code) }

func cloudflareFailure(status int, body io.Reader) error {
	var answer struct {
		Errors []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	_ = json.NewDecoder(io.LimitReader(body, 16*1024)).Decode(&answer)
	for _, failure := range answer.Errors {
		if failure.Code == 6003 || failure.Code == 9109 {
			return ErrHostKeyRefused
		}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return ErrHostKeyRefused
	}
	return cloudflareStatusError{code: status}
}
