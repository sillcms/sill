package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"gocms/api/internal/logging"
)

// cdnPurgeBatch is the default size of one purge request; Cloudflare accepts
// at most 100 tags per request.
const cdnPurgeBatch = 100

// CDNPurgeSettings configures a generic HTTP cache-tag purge.
type CDNPurgeSettings struct {
	URL        logging.Secret
	Method     string
	AuthHeader string
	Auth       logging.Secret
	// Field is the JSON key that holds the tag or URL list in the request body.
	Field string
	// Batch is the most tags or URLs one request carries; 0 means 100.
	Batch int
	// URLs switches the publisher to purge by URL: it turns the published tags
	// into the absolute URLs of the pages that carry them.
	URLs func(ctx context.Context, tags []string) ([]string, error)
	// MaxURLs caps one purge by URL. A larger purge, or one with the site tag,
	// calls PurgeAllURL when it is set and otherwise sends the first MaxURLs.
	MaxURLs     int
	PurgeAllURL logging.Secret
	// PurgeAllBody is sent as is to PurgeAllURL; empty sends no body.
	PurgeAllBody string
}

// CDNPurgePublisher asks a CDN to drop every response carrying one of the
// published tags. The front door sends those tags to the CDN in a response header.
// With URLs set it purges the pages carrying the tags by URL instead.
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
	items := uniqueTags(event.Tags)
	if p.settings.URLs != nil && len(items) > 0 {
		if p.settings.PurgeAllURL != "" && slices.Contains(items, "site") {
			return p.purgeAll(ctx)
		}
		urls, err := p.settings.URLs(ctx, items)
		if err != nil {
			return fmt.Errorf("cdn purge: %w", err)
		}
		if len(urls) > p.settings.MaxURLs {
			if p.settings.PurgeAllURL != "" {
				return p.purgeAll(ctx)
			}
			// Pages past the cap stay cached until their s-maxage runs out.
			slog.WarnContext(ctx, "cdn purge capped", "event", "deploy.cdn_purge_capped", "urls", len(urls), "max_urls", p.settings.MaxURLs)
			urls = urls[:p.settings.MaxURLs]
		}
		items = urls
	}
	batch := p.settings.Batch
	if batch <= 0 {
		batch = cdnPurgeBatch
	}
	for start := 0; start < len(items); start += batch {
		body, err := json.Marshal(map[string][]string{p.settings.Field: items[start:min(start+batch, len(items))]})
		if err != nil {
			return fmt.Errorf("cdn purge: %w", err)
		}
		if err := p.send(ctx, p.settings.URL, body); err != nil {
			return err
		}
	}
	return nil
}

func (p *CDNPurgePublisher) purgeAll(ctx context.Context) error {
	var body []byte
	if p.settings.PurgeAllBody != "" {
		body = []byte(p.settings.PurgeAllBody)
	}
	return p.send(ctx, p.settings.PurgeAllURL, body)
}

func (p *CDNPurgePublisher) send(ctx context.Context, target logging.Secret, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, p.settings.Method, string(target), bytes.NewReader(body))
	if err != nil {
		// The parse error quotes the URL, which may carry a key.
		return errors.New("cdn purge: invalid purge URL")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
