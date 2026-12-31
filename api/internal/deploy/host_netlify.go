package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
)

const (
	netlifyAPIBase       = "https://api.netlify.com/api/v1"
	netlifyDeploySpacing = 20 * time.Second
	// Netlify itself ends a request after 30 seconds.
	netlifyRequestTimeout = 35 * time.Second
	// The general limit starts again every minute; the limits on deploys take
	// longer and end the upload.
	netlifyLongestPause = 90 * time.Second
	netlifyMostPauses   = 20
)

var (
	errNetlifyFailed  = errors.New("netlify upload failed")
	errNetlifyTimeout = errors.New("netlify upload timed out")
)

// NetlifyHost uses site ids for every operation, even when a site is renamed.
type NetlifyHost struct {
	http *http.Client
	Now  func() time.Time
	Wait func(context.Context, time.Duration) error
	// uploading requests wait out the general rate limit; a person who checks a
	// key gets the answer at once.
	uploading bool
}

func NewNetlifyHost(client *http.Client) *NetlifyHost {
	if client == nil {
		client = &http.Client{}
	}
	c := *client
	if c.Timeout == 0 {
		c.Timeout = netlifyRequestTimeout
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || len(via) > 0 && (req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme) {
			return errNetlifyFailed
		}
		return nil
	}
	return &NetlifyHost{http: &c, Now: time.Now, Wait: func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
}

func (*NetlifyHost) Kind() string { return "netlify" }

type netlifySite struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CustomDomain string `json:"custom_domain"`
	SSLURL       string `json:"ssl_url"`
	Prevent      bool   `json:"prevent_non_git_prod_deploys"`
	Published    struct {
		ID string `json:"id"`
	} `json:"published_deploy"`
}

func (s netlifySite) project() HostProject {
	address := s.SSLURL
	if s.CustomDomain != "" {
		address = "https://" + s.CustomDomain
	}
	return HostProject{ID: s.ID, Name: s.Name, Address: address}
}
func (h *NetlifyHost) Projects(ctx context.Context, c HostCredentials) ([]HostProject, error) {
	projects := []HostProject{}
	for page := 1; page <= 100; page++ {
		var sites []netlifySite
		if err := h.request(ctx, c, http.MethodGet, "/sites?page="+strconv.Itoa(page)+"&per_page=100", nil, "", &sites); err != nil {
			return nil, err
		}
		for _, s := range sites {
			projects = append(projects, s.project())
		}
		if len(sites) < 100 {
			return projects, nil
		}
	}
	return projects, nil
}

func netlifySiteID(c HostCredentials) string {
	if c.ProjectID != "" {
		return c.ProjectID
	}
	return c.Project
}

func (h *NetlifyHost) site(ctx context.Context, c HostCredentials) (netlifySite, error) {
	var s netlifySite
	if err := ValidateHostProject("netlify", c.AccountID, netlifySiteID(c), false); err != nil {
		return s, err
	}
	err := h.request(ctx, c, http.MethodGet, "/sites/"+url.PathEscape(netlifySiteID(c)), nil, "", &s)
	return s, err
}

func (h *NetlifyHost) Project(ctx context.Context, c HostCredentials) (HostProject, error) {
	s, err := h.site(ctx, c)
	return s.project(), err
}

func (h *NetlifyHost) Test(ctx context.Context, c HostCredentials) (HostTestResult, error) {
	if netlifySiteID(c) == "" {
		_, err := h.Projects(ctx, c)
		return HostTestResult{}, err
	}
	_, err := h.site(ctx, c)
	return HostTestResult{ProjectReachable: err == nil}, err
}

func (h *NetlifyHost) TestPublish(ctx context.Context, c HostCredentials) error {
	s, err := h.site(ctx, c)
	if err != nil {
		return err
	}
	if s.Prevent {
		return withReason(ReasonNetlifyGitOnly, errors.New("netlify site prevents api production deploys"))
	}
	return nil
}

// ValidateHostProject owns the kind-specific request identifiers. Netlify's
// request project is an id; its saved project is a display name.
func ValidateHostProject(kind, account, project string, optional bool) error {
	switch kind {
	case "cloudflare":
		if !ValidCloudflareIdentifier(account) {
			return ValidationError{Msg: "account id is not identifier-shaped", Field: "account_id"}
		}
		if project == "" {
			if !optional {
				return ValidationError{Msg: "project is not identifier-shaped", Field: "project"}
			}
		} else if !ValidCloudflareProjectName(project) {
			return ValidationError{Msg: "project is not identifier-shaped", Field: "project"}
		}
	case "netlify":
		if account != "" {
			return ValidationError{Msg: "account_id must be empty for Netlify", Field: "account_id"}
		}
		if optional && project == "" {
			return nil
		}
		id, err := uuid.Parse(project)
		if err != nil || len(project) != 36 || id == uuid.Nil {
			return ValidationError{Msg: "project must be a Netlify site id", Field: "project"}
		}
	default:
		return ValidationError{Msg: "kind must be cloudflare or netlify", Field: "kind"}
	}
	return nil
}

// NetlifyRateLimit carries only the retry delay, never the remote error body.
type NetlifyRateLimit struct{ After time.Duration }

func (*NetlifyRateLimit) Error() string { return "netlify rate limited" }

func (h *NetlifyHost) request(ctx context.Context, c HostCredentials, method, path string, body io.ReadSeeker, contentType string, out any) error {
	pauses := 0
	for attempt := 0; attempt < 3; attempt++ {
		if body != nil {
			if _, err := body.Seek(0, io.SeekStart); err != nil {
				return errNetlifyFailed
			}
		}
		var requestBody io.Reader
		if body != nil {
			requestBody = io.NopCloser(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, netlifyAPIBase+path, requestBody)
		if err != nil {
			return errNetlifyFailed
		}
		req.Header.Set("Authorization", "Bearer "+c.Token)
		req.Header.Set("User-Agent", "Sill")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := h.http.Do(req)
		if err == nil {
			if resp.StatusCode == http.StatusTooManyRequests {
				_ = resp.Body.Close()
				after := 15 * time.Minute
				if reset, e := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); e == nil {
					left := time.Unix(reset, 0).Sub(h.Now())
					if h.uploading && method != http.MethodPost && left <= netlifyLongestPause && pauses < netlifyMostPauses {
						pauses++
						attempt--
						if err := h.Wait(ctx, max(0, left)+time.Second); err != nil {
							return withReason(ReasonNetlifyTimedOut, errNetlifyTimeout)
						}
						continue
					}
					after = max(time.Minute, min(time.Hour, left))
				}
				return withReason(ReasonNetlifyRateLimited, &NetlifyRateLimit{After: after})
			}
			if resp.StatusCode < 500 {
				defer func() { _ = resp.Body.Close() }()
				switch resp.StatusCode {
				case http.StatusUnauthorized, http.StatusForbidden:
					return withReason(ReasonNetlifyKeyRefused, ErrHostKeyRefused)
				case http.StatusNotFound:
					return withReason(ReasonNetlifySiteMissing, ErrHostProjectMissing)
				}
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					return withReason(ReasonNetlifyFailed, errNetlifyFailed)
				}
				if out != nil && json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out) != nil {
					return withReason(ReasonNetlifyFailed, errNetlifyFailed)
				}
				return nil
			}
			_ = resp.Body.Close()
		}
		if ctx.Err() != nil {
			return withReason(ReasonNetlifyTimedOut, errNetlifyTimeout)
		}
		if method == http.MethodPost || attempt == 2 {
			break
		}
		if err := h.Wait(ctx, time.Duration(attempt+1)*time.Second); err != nil {
			return withReason(ReasonNetlifyTimedOut, errNetlifyTimeout)
		}
	}
	return withReason(ReasonNetlifyFailed, errNetlifyFailed)
}
