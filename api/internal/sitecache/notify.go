package sitecache

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
)

// NotifyChannel carries cache purge broadcasts to every front-door instance.
const NotifyChannel = "sitecache_purge"

const maxNotifyPayloadBytes = 7000 // PostgreSQL's hard limit is 8000 bytes.

type purgeMessage struct {
	Tags []string `json:"tags"`
}

// CachePublisher is the "cache" publisher driver. It only broadcasts; every
// instance's NotifyListener applies the purge to its own store, including the
// instance that sent the notification.
type CachePublisher struct {
	Pool    *pgxpool.Pool
	Channel string
}

func (p CachePublisher) Publish(ctx context.Context, event deploy.PublishEvent) error {
	channel := p.Channel
	if channel == "" {
		channel = NotifyChannel
	}
	return NotifyPurge(ctx, p.Pool, channel, PublishTags(event.Tags))
}

// PublishTags is the full set of tags a publish purges: the changed tags plus
// the public API, whose responses are not tagged by what they list.
func PublishTags(tags []string) []string {
	return append(append([]string(nil), tags...), publicAPITag)
}

// NotifyPurge broadcasts tag purges. Tags are batched, but every payload stays
// well below PostgreSQL's NOTIFY payload limit.
func NotifyPurge(ctx context.Context, pool *pgxpool.Pool, channel string, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	tags = uniqueStrings(tags)
	for _, batch := range tagBatches(tags) {
		payload, err := json.Marshal(purgeMessage{Tags: batch})
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

func tagBatches(tags []string) [][]string {
	var batches [][]string
	batch := []string{}
	for _, tag := range tags {
		candidate := append(append([]string{}, batch...), tag)
		payload, _ := json.Marshal(purgeMessage{Tags: candidate})
		if len(batch) > 0 && len(payload) > maxNotifyPayloadBytes {
			batches = append(batches, batch)
			batch = []string{tag}
		} else {
			batch = candidate
		}
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

// RedirectReloader is implemented by RedirectCache.
type RedirectReloader interface {
	Reload(ctx context.Context) error
}

// NotifyListener listens on the PostgreSQL purge channel and applies every
// broadcast to this instance's store.
type NotifyListener struct {
	Pool      *pgxpool.Pool
	Store     Store
	Channel   string
	Redirects RedirectReloader
	// Settings is reloaded on every purge notification, before the pages.
	Settings RedirectReloader
	OnError  func(error)

	listened bool
}

func (l *NotifyListener) Run(ctx context.Context) error {
	for {
		err := l.runOnce(ctx)
		if ctx.Err() != nil {
			return err
		}
		// PostgreSQL connections can drop on failovers and deploys. Cache
		// invalidation is critical, so keep listening instead of silently
		// turning this instance into a permanently stale cache.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (l *NotifyListener) runOnce(ctx context.Context) error {
	channel := l.Channel
	if channel == "" {
		channel = NotifyChannel
	}
	conn, err := l.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `LISTEN `+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	// Notifications sent while the connection was down are lost, so settings
	// reload after every reconnect. The first connect needs none: the cache
	// was loaded at startup.
	if l.listened && l.Settings != nil {
		if err := reloadWithRetry(ctx, l.Settings); err != nil && !errors.Is(err, context.Canceled) && l.OnError != nil {
			l.OnError(err)
		}
	}
	l.listened = true
	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var message purgeMessage
		if err := json.Unmarshal([]byte(notification.Payload), &message); err != nil {
			continue // a malformed payload is not a reason to stop invalidating content
		}
		// Settings reload before the purge: a page rendered between the two
		// would otherwise be cached with the old settings.
		if l.Settings != nil {
			if err := reloadWithRetry(ctx, l.Settings); err != nil && !errors.Is(err, context.Canceled) && l.OnError != nil {
				l.OnError(err)
			}
		}
		if err := purgeWithRetry(ctx, l.Store, message.Tags, l.OnError); err != nil {
			return err
		}
		if l.Redirects != nil && reloadsRedirects(message.Tags) {
			if err := l.Redirects.Reload(ctx); err != nil && !errors.Is(err, context.Canceled) && l.OnError != nil {
				l.OnError(err)
			}
		}
	}
}

// purgeRetryWaits space out retries of a failed purge; the last one repeats.
var purgeRetryWaits = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second}

// purgeWithRetry runs the purge until it succeeds or ctx ends. A notification
// is delivered once, so giving up on a purge that failed (a shared cache server
// that is down) would leave its pages fresh once the server is back. Later
// notifications wait in the PostgreSQL connection meanwhile. It reports only
// the first failure of a run to onError.
func purgeWithRetry(ctx context.Context, store Store, tags []string, onError func(error)) error {
	for attempt := 0; ; attempt++ {
		err := store.PurgeTags(ctx, tags)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 0 && onError != nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(purgeRetryWaits[min(attempt, len(purgeRetryWaits)-1)]):
		}
	}
}

func reloadsRedirects(tags []string) bool {
	for _, tag := range tags {
		if tag == "site" || tag == "redirects" {
			return true
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// settingsReloadWaits space out retries of a failed settings reload. The purge
// still runs after the last one: skipping it would leave content stale too, and
// when the database is really down renders fail and stale-if-error serves the
// cached pages instead of caching new ones.
var settingsReloadWaits = []time.Duration{100 * time.Millisecond, 400 * time.Millisecond}

func reloadWithRetry(ctx context.Context, r RedirectReloader) error {
	err := r.Reload(ctx)
	for _, wait := range settingsReloadWaits {
		if err == nil || errors.Is(err, context.Canceled) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		err = r.Reload(ctx)
	}
	return err
}
