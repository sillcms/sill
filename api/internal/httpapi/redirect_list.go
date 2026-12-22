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
)

// redirectList holds the encoded answer of GET /redirects, so any number of
// callers cost one read of the table every redirectListTTL.
type redirectList struct {
	list func(context.Context) ([]redirects.Redirect, error)
	ttl  time.Duration

	turn chan struct{} // holds one value while a caller reads or refreshes body
	body []byte
	read time.Time
}

func newRedirectList(list func(context.Context) ([]redirects.Redirect, error)) *redirectList {
	return &redirectList{list: list, ttl: redirectListTTL, turn: make(chan struct{}, 1)}
}

// get returns the encoded list. Callers must not change it.
func (l *redirectList) get(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, redirectListTimeout)
	defer cancel()
	select {
	case l.turn <- struct{}{}:
		defer func() { <-l.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if l.body != nil && time.Since(l.read) < l.ttl {
		return l.body, nil
	}
	read := time.Now()
	list, err := l.list(ctx)
	if err != nil {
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
