package httpapi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/redirects"
)

// RedirectListRate is how many times a minute one client may read the full
// redirect list. A static build reads it once.
const RedirectListRate = 30

const (
	// redirectListTTL must stay well under the wait between a change and the
	// static build it queues (DEPLOY_DEBOUNCE), or the build could miss it.
	redirectListTTL     = 5 * time.Second
	redirectListTimeout = 10 * time.Second
	// redirectListRetry is how long callers get a failed read's error before
	// the table is read again.
	redirectListRetry = time.Second
)

// redirectList holds the encoded answer of GET /redirects, so any number of
// callers cost one read of the table every redirectListTTL, or every
// redirectListRetry while reads fail.
type redirectList struct {
	list  func(context.Context) ([]redirects.Redirect, error)
	ttl   time.Duration
	retry time.Duration

	turn chan struct{} // holds one value while a caller reads or refreshes body
	body []byte
	read time.Time

	err    error // the last failed read's
	failed time.Time
}

func newRedirectList(list func(context.Context) ([]redirects.Redirect, error)) *redirectList {
	return &redirectList{list: list, ttl: redirectListTTL, retry: redirectListRetry, turn: make(chan struct{}, 1)}
}

// get returns the encoded list. Callers must not change it.
func (l *redirectList) get(ctx context.Context) ([]byte, error) {
	wait, cancel := context.WithTimeout(ctx, redirectListTimeout)
	defer cancel()
	select {
	case l.turn <- struct{}{}:
		defer func() { <-l.turn }()
	case <-wait.Done():
		return nil, wait.Err()
	}
	if l.body != nil && time.Since(l.read) < l.ttl {
		return l.body, nil
	}
	if l.err != nil && time.Since(l.failed) < l.retry {
		return nil, l.err
	}
	read := time.Now()
	// The read has its own timeout, so the wait for a turn does not shorten it.
	reading, done := context.WithTimeout(ctx, redirectListTimeout)
	defer done()
	list, err := l.list(reading)
	if err != nil {
		// A caller that gave up says nothing about the table.
		if ctx.Err() == nil {
			l.err, l.failed = err, time.Now()
		}
		return nil, err
	}
	// The build needs only the rule; who added it and its hits stay in the admin API.
	type buildRedirect struct {
		ID         uuid.UUID `json:"id"`
		SourcePath string    `json:"source_path"`
		Target     string    `json:"target"`
		Status     int       `json:"status"`
		// The static export writes these rules only where its build has
		// no page or file at the source.
		OnlyWhenMissing bool      `json:"only_when_missing"`
		CreatedAt       time.Time `json:"created_at"`
		UpdatedAt       time.Time `json:"updated_at"`
	}
	out := make([]buildRedirect, len(list))
	for i, r := range list {
		out[i] = buildRedirect{ID: r.ID, SourcePath: r.SourcePath, Target: r.Target, Status: r.Status, OnlyWhenMissing: r.OnlyWhenMissing, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	}
	body, err := json.Marshal(dataEnvelope{Data: out})
	if err != nil {
		return nil, err
	}
	l.body, l.read = body, read
	return body, nil
}
