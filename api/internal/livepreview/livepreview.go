// Package livepreview holds the unsaved drafts the entry editor's live preview
// draws. A draft lives only in this process's memory: it is never written to
// the database or the page cache, and it is bound to the browser session that
// sent it, so it stops opening when that session ends.
package livepreview

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/settings"
)

// TokenPrefix starts every live preview token, so the renderer's preview route
// can tell one from a share link's token.
const TokenPrefix = "lp_"

// TTL is how long a draft opens after its last update. The editor's pane
// resends its draft well inside this while it is open, so only an abandoned
// pane runs out.
const TTL = 30 * time.Minute

// Limits on what the store holds in memory. A draft over MaxDraftBytes is
// refused. A session holds at most MaxSessionDrafts entries and as many themes, a user's sessions
// together at most MaxUserBytes, and the store at most MaxTotalBytes. A
// session over its draft cap loses its own oldest of that kind; a user over the byte
// limits loses that user's oldest drafts, from any of their sessions. Another
// user's drafts are never evicted, so one user cannot fill the store alone.
const (
	MaxDraftBytes    = 512 << 10
	MaxSessionDrafts = 20
	MaxUserBytes     = 8 << 20
	MaxTotalBytes    = 64 << 20
)

// sweepEvery is how often expired drafts are reclaimed while any are held.
const sweepEvery = time.Minute

var (
	// ErrNotFound means no draft has the token, or it has run out.
	ErrNotFound = errors.New("live preview not found")
	// ErrTooLarge means the draft is over MaxDraftBytes.
	ErrTooLarge = errors.New("live preview draft is too large")
	// ErrFull means the store's byte budget has no room even after dropping the
	// sender's own older drafts.
	ErrFull = errors.New("live preview store is full")
)

// Draft is one editor's unsaved copy of an entry, or the theme an administrator
// is trying out: then Theme is set, and EntryID and Input are empty.
type Draft struct {
	Theme     *settings.PublicTheme
	EntryID   uuid.UUID
	SessionID uuid.UUID
	UserID    uuid.UUID
	Input     content.Input
	ExpiresAt time.Time
	// Revision is the pane's counter for the update that wrote this draft.
	Revision int64

	size    int
	updated time.Time
	token   string
	key     key
}

// key names a session's draft of an entry, or by its content one of its themes.
type key struct {
	session uuid.UUID
	entry   uuid.UUID
	theme   [sha256.Size]byte
}

// Store keeps drafts by token. The zero value is not usable; call NewStore.
type Store struct {
	mu     sync.Mutex
	now    func() time.Time
	drafts map[string]*Draft
	tokens map[key]string
	bytes  int
	timer  *time.Timer
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{now: time.Now, drafts: map[string]*Draft{}, tokens: map[key]string{}}
}

// IsToken reports whether token has the live preview form.
func IsToken(token string) bool {
	return strings.HasPrefix(token, TokenPrefix)
}

// Put saves the session's draft of the entry and returns its token. size is
// the length of the request body the draft came from. The same session and
// entry keep one token, so the editor's frame keeps its address and reloads in
// place. A revision older than the one the store holds is ignored: a slow
// earlier request cannot put older text over a newer draft, and the held
// draft's token is returned.
func (s *Store) Put(sessionID, userID, entryID uuid.UUID, in content.Input, size int, revision int64) (string, time.Time, error) {
	return s.put(Draft{SessionID: sessionID, UserID: userID, EntryID: entryID, Input: in, size: size, Revision: revision, key: key{session: sessionID, entry: entryID}})
}

// PutTheme saves a theme the session is trying out and returns its token. Each
// theme with its options has a token of its own, which never shows another one:
// an open preview stays what its page says, whatever another tab or a late
// request sends. The same theme sent again keeps its token and lasts longer.
func (s *Store) PutTheme(sessionID, userID uuid.UUID, theme settings.PublicTheme, size int) (string, time.Time, error) {
	content, err := json.Marshal(theme)
	if err != nil {
		return "", time.Time{}, err
	}
	return s.put(Draft{SessionID: sessionID, UserID: userID, Theme: &theme, size: size, key: key{session: sessionID, theme: sha256.Sum256(content)}})
}

func (s *Store) put(next Draft) (string, time.Time, error) {
	sessionID, userID, size, revision := next.SessionID, next.UserID, next.size, next.Revision
	if size > MaxDraftBytes {
		return "", time.Time{}, ErrTooLarge
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweep(now)
	k := next.key
	if token, ok := s.tokens[k]; ok {
		held := s.drafts[token]
		if revision < held.Revision {
			return token, held.ExpiresAt, nil
		}
		s.bytes += size - held.size
		held.Input, held.Theme, held.size, held.Revision = next.Input, next.Theme, size, revision
		held.ExpiresAt, held.updated = now.Add(TTL), now
		if !s.makeRoom(sessionID, userID, next.Theme != nil, token, false, 0) {
			s.drop(token)
			return "", time.Time{}, ErrFull
		}
		return token, held.ExpiresAt, nil
	}
	if !s.makeRoom(sessionID, userID, next.Theme != nil, "", true, size) {
		return "", time.Time{}, ErrFull
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", time.Time{}, err
	}
	token := TokenPrefix + hex.EncodeToString(random[:])
	d := &next
	d.ExpiresAt, d.updated, d.token = now.Add(TTL), now, token
	s.drafts[token] = d
	s.tokens[k] = token
	s.bytes += size
	s.arm()
	return token, d.ExpiresAt, nil
}

// makeRoom evicts drafts, never keep, until the session is under its draft
// cap and the user and the store are under their byte limits, with room for
// one more draft of the given size when adding. The draft cap counts entries
// and themes apart and evicts the session's oldest of the same kind, so trying
// out themes never closes an entry's preview; the byte limits evict the user's
// oldest, and for a theme only an older theme. It reports
// whether there is room.
func (s *Store) makeRoom(sessionID, userID uuid.UUID, theme bool, keep string, adding bool, size int) bool {
	extra := 0
	if adding {
		extra = 1
	}
	for {
		var count, userBytes int
		var oldestOfSession, oldestOfUser *Draft
		for _, d := range s.drafts {
			if d.UserID != userID {
				continue
			}
			userBytes += d.size
			evictable := d.token != keep
			if evictable && (!theme || d.Theme != nil) && (oldestOfUser == nil || d.updated.Before(oldestOfUser.updated)) {
				oldestOfUser = d
			}
			if d.SessionID != sessionID || (d.Theme != nil) != theme {
				continue
			}
			count++
			if evictable && (oldestOfSession == nil || d.updated.Before(oldestOfSession.updated)) {
				oldestOfSession = d
			}
		}
		var victim *Draft
		switch {
		case count+extra > MaxSessionDrafts:
			victim = oldestOfSession
		case userBytes+size > MaxUserBytes || s.bytes+size > MaxTotalBytes:
			victim = oldestOfUser
		default:
			return true
		}
		if victim == nil {
			return false
		}
		s.drop(victim.token)
	}
}

// Open returns the draft for token, or ErrNotFound. An expired draft is
// dropped on the spot.
func (s *Store) Open(token string) (Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[token]
	if !ok {
		return Draft{}, ErrNotFound
	}
	if !s.now().Before(d.ExpiresAt) {
		s.drop(token)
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

// ForgetSession drops every draft the user's session sent. Sign-out and
// revoking a session call it; a session id that is not the user's drops nothing.
func (s *Store) ForgetSession(userID, sessionID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, d := range s.drafts {
		if d.SessionID == sessionID && d.UserID == userID {
			s.drop(token)
		}
	}
}

// ForgetUserExcept drops the drafts of every session of the user but keep.
// Signing out the user's other sessions calls it.
func (s *Store) ForgetUserExcept(userID, keep uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, d := range s.drafts {
		if d.UserID == userID && d.SessionID != keep {
			s.drop(token)
		}
	}
}

// Sweep drops every expired draft.
func (s *Store) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.now())
}

// Stats reports how many drafts and bytes the store holds.
func (s *Store) Stats() (drafts, bytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.drafts), s.bytes
}

func (s *Store) sweep(now time.Time) {
	for token, d := range s.drafts {
		if !now.Before(d.ExpiresAt) {
			s.drop(token)
		}
	}
}

// arm schedules the next sweep unless one is waiting. The timer stops itself
// when the store is empty, so an idle store runs nothing.
func (s *Store) arm() {
	if s.timer != nil {
		return
	}
	s.timer = time.AfterFunc(sweepEvery, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.timer = nil
		s.sweep(s.now())
		if len(s.drafts) > 0 {
			s.arm()
		}
	})
}

func (s *Store) drop(token string) {
	d, ok := s.drafts[token]
	if !ok {
		return
	}
	s.bytes -= d.size
	delete(s.drafts, token)
	delete(s.tokens, d.key)
}
