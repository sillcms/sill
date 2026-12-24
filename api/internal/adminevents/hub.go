// Package adminevents broadcasts thin invalidation signals to signed-in admin
// tabs over Server-Sent Events, fanned out across API instances with
// PostgreSQL LISTEN/NOTIFY. Events carry identifiers, version counters and job
// status transitions only; clients read updated records from the guarded REST
// routes.
package adminevents

import (
	"sync"

	"github.com/google/uuid"
)

const (
	TypeConnected     = "connected"
	TypeHeartbeat     = "heartbeat"
	TypeRotate        = "rotate"
	TypeNotification  = "notification"
	TypeEntryChanged  = "entry.changed"
	TypeReviewChanged = "review.changed"
	TypeJobChanged    = "job.changed"

	JobDeploy = "deploy"
	JobImport = "import"
	JobExport = "export"
	JobBackup = "backup"

	defaultMaxStreamsPerUser = 5
	subscriberBuffer         = 16
)

// Event is the internal invalidation envelope published on the admin_events
// channel. UserID and AuthorID scope which subscribers may receive the event
// and are omitted from WireEvent before writing to clients.
type Event struct {
	Type         string     `json:"type"`
	UserID       *uuid.UUID `json:"user_id,omitempty"`
	ActorID      *uuid.UUID `json:"actor_id,omitempty"`
	EntryID      *uuid.UUID `json:"entry_id,omitempty"`
	AuthorID     *uuid.UUID `json:"author_id,omitempty"`
	Version      *int       `json:"version,omitempty"`
	TermsVersion *int       `json:"terms_version,omitempty"`
	Kind         string     `json:"kind,omitempty"`
	JobID        string     `json:"job_id,omitempty"`
	Status       string     `json:"status,omitempty"`
}

// WireEvent is the JSON payload written to an SSE stream.
type WireEvent struct {
	Type         string     `json:"type"`
	ActorID      *uuid.UUID `json:"actor_id,omitempty"`
	EntryID      *uuid.UUID `json:"entry_id,omitempty"`
	Version      *int       `json:"version,omitempty"`
	TermsVersion *int       `json:"terms_version,omitempty"`
	Kind         string     `json:"kind,omitempty"`
	JobID        string     `json:"job_id,omitempty"`
	Status       string     `json:"status,omitempty"`
}

// Wire strips server-only routing fields from e.
func (e Event) Wire() WireEvent {
	return WireEvent{
		Type:         e.Type,
		ActorID:      e.ActorID,
		EntryID:      e.EntryID,
		Version:      e.Version,
		TermsVersion: e.TermsVersion,
		Kind:         e.Kind,
		JobID:        e.JobID,
		Status:       e.Status,
	}
}

// Hub tracks open admin SSE streams on this server instance and delivers each
// broadcast only to subscribers permitted to see it.
type Hub struct {
	mu                sync.RWMutex
	byUser            map[uuid.UUID][]*Subscription
	closed            bool
	maxStreamsPerUser int
}

// NewHub returns a Hub capped at five concurrent streams per user.
func NewHub() *Hub {
	return &Hub{
		byUser:            make(map[uuid.UUID][]*Subscription),
		maxStreamsPerUser: defaultMaxStreamsPerUser,
	}
}

// Subscription represents one open SSE stream.
type Subscription struct {
	hub    *Hub
	userID uuid.UUID
	allow  func(Event) bool
	ch     chan WireEvent
	closed bool
}

// Events returns the stream's outbound event channel. It closes when the
// subscription is closed, evicted or shut down.
func (s *Subscription) Events() <-chan WireEvent {
	return s.ch
}

// UpdateFilter replaces the predicate used to filter future broadcasts, so a
// role change or withdrawn publishing right applies to an already-open stream.
func (s *Subscription) UpdateFilter(allow func(Event) bool) {
	if allow == nil {
		return
	}
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if !s.closed {
		s.allow = allow
	}
}

// Close removes the subscription from its hub and closes Events.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.removeLocked(s)
}

// Subscribe opens a new stream for userID whose events are filtered by allow.
// When userID already holds the per-user stream limit, its oldest stream is
// closed first so a browser reload never locks itself out. Subscribe returns a
// pre-closed subscription after Hub.Close or when userID or allow is empty.
func (h *Hub) Subscribe(userID uuid.UUID, allow func(Event) bool) *Subscription {
	ch := make(chan WireEvent, subscriberBuffer)
	sub := &Subscription{hub: h, ch: ch}
	if userID == uuid.Nil || allow == nil {
		close(ch)
		sub.closed = true
		return sub
	}
	sub.userID = userID
	sub.allow = allow

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(ch)
		sub.closed = true
		return sub
	}
	limit := h.maxStreamsPerUser
	if limit <= 0 {
		limit = defaultMaxStreamsPerUser
	}
	for len(h.byUser[userID]) >= limit {
		h.removeLocked(h.byUser[userID][0])
	}
	h.byUser[userID] = append(h.byUser[userID], sub)
	return sub
}

// Broadcast delivers ev to every connected subscriber whose current role and
// capabilities permit seeing it. Subscribers whose buffer is full are evicted
// so a stalled connection never blocks callers.
func (h *Hub) Broadcast(ev Event) {
	wire := ev.Wire()
	var slow []*Subscription

	h.mu.RLock()
	if h.closed || len(h.byUser) == 0 {
		h.mu.RUnlock()
		return
	}
	for _, subs := range h.byUser {
		for _, sub := range subs {
			if sub.closed || !sub.allow(ev) {
				continue
			}
			select {
			case sub.ch <- wire:
			default:
				slow = append(slow, sub)
			}
		}
	}
	h.mu.RUnlock()

	if len(slow) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sub := range slow {
		h.removeLocked(sub)
	}
}

// Close closes every active subscription and refuses further subscriptions.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	h.closeAllLocked()
}

// CloseStreams closes every active subscription; new ones stay welcome. Each
// client reconnects and refetches what it may have missed.
func (h *Hub) CloseStreams() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeAllLocked()
}

func (h *Hub) closeAllLocked() {
	for _, subs := range h.byUser {
		// Copy because removeLocked mutates h.byUser[userID].
		snapshot := append([]*Subscription(nil), subs...)
		for _, sub := range snapshot {
			h.removeLocked(sub)
		}
	}
}

// ActiveStreams reports the total number of open streams on this hub.
func (h *Hub) ActiveStreams() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, subs := range h.byUser {
		n += len(subs)
	}
	return n
}

func (h *Hub) removeLocked(target *Subscription) {
	if target.closed {
		return
	}
	target.closed = true
	close(target.ch)

	subs := h.byUser[target.userID]
	for i, sub := range subs {
		if sub == target {
			subs = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	if len(subs) == 0 {
		delete(h.byUser, target.userID)
		return
	}
	h.byUser[target.userID] = subs
}
