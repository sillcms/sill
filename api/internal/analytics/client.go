// Package analytics fills the stored visit reports from the Plausible Stats
// API and serves them to the admin. The API key is configuration only: this
// package keeps it in memory, sends it as a bearer token and never stores,
// logs or returns it, or anything the provider answered with.
package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gocms/api/internal/logging"
)

const (
	requestTimeout  = 15 * time.Second
	maxResponseSize = 4 << 20
	dateLayout      = time.DateOnly
)

// ProviderError is a failed provider call. It carries the HTTP status (0 when
// no response arrived) and nothing else: the response body and the request
// never reach an error string.
type ProviderError struct{ Status int }

func (e *ProviderError) Error() string {
	if e.Status == 0 {
		return "analytics provider request failed"
	}
	return fmt.Sprintf("analytics provider answered %d", e.Status)
}

// Day is one day's totals.
type Day struct {
	Date      time.Time
	Visitors  int
	Pageviews int
}

// Page is a path and its page views.
type Page struct {
	Path  string
	Views int
}

// Client calls the Plausible Stats API.
type Client struct {
	http    *http.Client
	baseURL string
	key     logging.Secret
}

// NewClient returns a client for the Plausible instance at baseURL. All calls
// share one http.Client with a timeout.
func NewClient(baseURL string, key logging.Secret) *Client {
	return &Client{
		http: &http.Client{
			Timeout: requestTimeout,
			// A redirect would resend the key to another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		baseURL: strings.TrimRight(baseURL, "/"),
		key:     key,
	}
}

// Configured reports whether an API key is set.
func (c *Client) Configured() bool { return c.key != "" }

type queryBody struct {
	SiteID     string     `json:"site_id"`
	Metrics    []string   `json:"metrics"`
	DateRange  [2]string  `json:"date_range"`
	Dimensions []string   `json:"dimensions"`
	OrderBy    [][]string `json:"order_by,omitempty"`
	Pagination *struct {
		Limit int `json:"limit"`
	} `json:"pagination,omitempty"`
}

type queryResult struct {
	// Results is nil when the answer has no results member or it is null.
	Results *[]struct {
		Dimensions []string  `json:"dimensions"`
		Metrics    []float64 `json:"metrics"`
	} `json:"results"`
}

func (c *Client) query(ctx context.Context, body queryBody) (queryResult, error) {
	var out queryResult
	payload, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("encode analytics query: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v2/query", bytes.NewReader(payload))
	if err != nil {
		return out, &ProviderError{}
	}
	req.Header.Set("Authorization", "Bearer "+string(c.key))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, &ProviderError{}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return out, &ProviderError{Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, &ProviderError{}
	}
	if len(raw) > maxResponseSize {
		return out, &ProviderError{}
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Results == nil {
		return queryResult{}, &ProviderError{}
	}
	return out, nil
}

// Daily returns visitors and page views per day from through to, both
// included. Days the provider leaves out have no row.
func (c *Client) Daily(ctx context.Context, siteID string, from, to time.Time) ([]Day, error) {
	res, err := c.query(ctx, queryBody{
		SiteID: siteID, Metrics: []string{"visitors", "pageviews"}, Dimensions: []string{"time:day"},
		DateRange: [2]string{from.Format(dateLayout), to.Format(dateLayout)},
	})
	if err != nil {
		return nil, err
	}
	days := make([]Day, 0, len(*res.Results))
	for _, r := range *res.Results {
		if len(r.Dimensions) != 1 || len(r.Metrics) != 2 {
			return nil, &ProviderError{}
		}
		date, err := time.Parse(dateLayout, r.Dimensions[0])
		if err != nil {
			return nil, &ProviderError{}
		}
		days = append(days, Day{Date: date, Visitors: int(r.Metrics[0]), Pageviews: int(r.Metrics[1])})
	}
	return days, nil
}

// TopPages returns up to limit paths by page views from through to, most
// viewed first.
func (c *Client) TopPages(ctx context.Context, siteID string, from, to time.Time, limit int) ([]Page, error) {
	body := queryBody{
		SiteID: siteID, Metrics: []string{"pageviews"}, Dimensions: []string{"event:page"},
		DateRange: [2]string{from.Format(dateLayout), to.Format(dateLayout)},
		OrderBy:   [][]string{{"pageviews", "desc"}},
	}
	body.Pagination = &struct {
		Limit int `json:"limit"`
	}{Limit: limit}
	res, err := c.query(ctx, body)
	if err != nil {
		return nil, err
	}
	pages := make([]Page, 0, len(*res.Results))
	for _, r := range *res.Results {
		if len(r.Dimensions) != 1 || len(r.Metrics) != 1 {
			return nil, &ProviderError{}
		}
		// A path that holds the key would be stored and shown to editors.
		if c.key != "" && strings.Contains(r.Dimensions[0], string(c.key)) {
			return nil, &ProviderError{}
		}
		pages = append(pages, Page{Path: r.Dimensions[0], Views: int(r.Metrics[0])})
	}
	return pages, nil
}

// IsProviderError reports whether err is a failed provider call.
func IsProviderError(err error) bool {
	_, ok := errors.AsType[*ProviderError](err)
	return ok
}
