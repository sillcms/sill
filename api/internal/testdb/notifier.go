package testdb

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/deploy"
)

// Notifier is the public change notifier for tests. Like the real one it
// records the tags and change as pending in the caller's transaction; it also
// keeps each call's tags for the test to inspect.
type Notifier struct {
	mu    sync.Mutex
	calls [][]string
}

func (n *Notifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...deploy.Change) error {
	if err := deploy.RecordPublicChangeTx(ctx, tx, tags, changes...); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, append([]string(nil), tags...))
	return nil
}

// Calls returns the tags of each call so far, oldest first.
func (n *Notifier) Calls() [][]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([][]string(nil), n.calls...)
}

// Tags returns the tags of every call so far in one list.
func (n *Notifier) Tags() []string {
	var tags []string
	for _, call := range n.Calls() {
		tags = append(tags, call...)
	}
	return tags
}

// Reset forgets the calls so far.
func (n *Notifier) Reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = nil
}
