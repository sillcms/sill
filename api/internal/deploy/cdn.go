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
	"time"

	"gocms/api/internal/logging"
)

// cdnPurgeBatch is the largest tag list one purge request carries; Cloudflare
// accepts at most 100 per request.
const cdnPurgeBatch = 100

// CDNPurgeSettings configures a generic HTTP cache-tag purge.
type CDNPurgeSettings struct {
	URL        logging.Secret
	Method     string
	AuthHeader string
	Auth       logging.Secret
	// Field is the JSON key that holds the tag list in the request body.
	Field string
}

// CDNPurgePublisher asks a CDN to drop every response carrying one of the
// published tags. The front door sends those tags to the CDN in a response header.
type CDNPurgePublisher struct {
	settings CDNPurgeSettings
	http     *http.Client
}

func NewCDNPurgePublisher(s CDNPurgeSettings) *CDNPurgePublisher {
	return &CDNPurgePublisher{settings: s, http: &http.Client{
		Timeout: 30 * time.Second,
		// A redirect would resend the auth header to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (p *CDNPurgePublisher) Publish(ctx context.Context, event PublishEvent) error {
	tags := uniqueTags(event.Tags)
	for start := 0; start < len(tags); start += cdnPurgeBatch {
		if err := p.purge(ctx, tags[start:min(start+cdnPurgeBatch, len(tags))]); err != nil {
			return err
		}
	}
	return nil
}

func (p *CDNPurgePublisher) purge(ctx context.Context, tags []string) error {
	body, err := json.Marshal(map[string][]string{p.settings.Field: tags})
	if err != nil {
		return fmt.Errorf("cdn purge: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, p.settings.Method, string(p.settings.URL), bytes.NewReader(body))
	if err != nil {
		// The parse error quotes the URL, which may carry a key.
		return errors.New("cdn purge: invalid purge URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if p.settings.Auth != "" {
		req.Header.Set(p.settings.AuthHeader, string(p.settings.Auth))
	}
	resp, err := p.http.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("cdn purge: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("cdn purge returned %d", resp.StatusCode)
	}
	return nil
}
