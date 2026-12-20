// Package livepreview holds the unsaved drafts the entry editor's live preview
// draws. A draft lives only in this process's memory: it is never written to
// the database or the page cache, and it is bound to the browser session that
// sent it, so it stops opening when that session ends.
package livepreview

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

// TokenPrefix starts every live preview token, so the renderer's preview route
// can tell one from a share link's token.
const TokenPrefix = "lp_"

// TTL is how long a draft opens after its last update. The editor sends a
// fresh copy while the pane is open, so only an abandoned pane runs out.
const TTL = 30 * time.Minute

// maxDrafts bounds memory: one signed-in editor holds one draft per entry.
const maxDrafts = 1000

// ErrNotFound means no draft has the token, or it has run out.
var ErrNotFound = errors.New("live preview not found")

// Draft is one editor's unsaved copy of an entry.
type Draft struct {
	EntryID   uuid.UUID
	SessionID uuid.UUID
	Input     content.Input
	ExpiresAt time.Time
}

type key struct {
	session uuid.UUID
	entry   uuid.UUID
}

// Store keeps drafts by token. The zero value is not usable; call NewStore.
type Store struct {
	mu     sync.Mutex
	now    func() time.Time
	drafts map[string]*Draft
	tokens map[key]string
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{now: time.Now, drafts: map[string]*Draft{}, tokens: map[key]string{}}
}

// IsToken reports whether token has the live preview form.
func IsToken(token string) bool {
	return strings.HasPrefix(token, TokenPrefix)
}

// Put saves the session's draft of the entry and returns its token. The same
// session and entry keep one token, so the editor's frame keeps its address
// and reloads in place.
func (s *Store) Put(sessionID, entryID uuid.UUID, in content.Input) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweep(now)
	k := key{session: sessionID, entry: entryID}
	expires := now.Add(TTL)
	if token, ok := s.tokens[k]; ok {
		s.drafts[token] = &Draft{EntryID: entryID, SessionID: sessionID, Input: in, ExpiresAt: expires}
		return token, expires, nil
	}
	if len(s.drafts) >= maxDrafts {
		return "", time.Time{}, errors.New("live preview store is full")
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", time.Time{}, err
	}
	token := TokenPrefix + hex.EncodeToString(random[:])
	s.drafts[token] = &Draft{EntryID: entryID, SessionID: sessionID, Input: in, ExpiresAt: expires}
	s.tokens[k] = token
	return token, expires, nil
}

// Open returns the draft for token, or ErrNotFound.
func (s *Store) Open(token string) (Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[token]
	if !ok || !s.now().Before(d.ExpiresAt) {
		return Draft{}, ErrNotFound
	}
	return *d, nil
}

// Forget drops the draft for token, once its session has ended.
func (s *Store) Forget(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop(token)
}

func (s *Store) sweep(now time.Time) {
	for token, d := range s.drafts {
		if !now.Before(d.ExpiresAt) {
			s.drop(token)
		}
	}
}

func (s *Store) drop(token string) {
	d, ok := s.drafts[token]
	if !ok {
		return
	}
	delete(s.drafts, token)
	delete(s.tokens, key{session: d.SessionID, entry: d.EntryID})
}
