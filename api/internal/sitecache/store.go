// Package sitecache implements the public front door: managed redirects, a
// host-agnostic page cache, stale-if-error and reverse proxying to Astro.
package sitecache

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Entry is one rendered HTML page. Expired entries are retained by stores when
// possible so the front door can serve them stale-if-error; purged entries are
// kept too but never served again.
type Entry struct {
	// Status is zero for a 200 page; a cached redirect keeps its 301.
	Status    int
	Body      []byte
	Header    map[string][]string
	Tags      []string
	ETag      string
	StoredAt  time.Time
	ExpiresAt time.Time
	// Purged is also set on an answer that a purge overtook while it rendered:
	// it goes to the visitor who waited for it, and no cache may keep it.
	Purged bool
	// Generation is the store's purge generation when the render started; a
	// tag purged after it makes the entry stale on arrival.
	Generation uint64
	// Build is the renderer build the page came from, which alone serves the
	// scripts and styles it links to; empty for an image and an API answer.
	Build string
}

func (e Entry) clone() Entry {
	out := e
	out.Body = append([]byte(nil), e.Body...)
	out.Tags = append([]string(nil), e.Tags...)
	out.Header = make(map[string][]string, len(e.Header))
	for key, values := range e.Header {
		out.Header[key] = append([]string(nil), values...)
	}
	return out
}

// Store is the cache-driver interface. It uses serializable values rather than
// memory-only internals so the Redis driver implements the same contract.
type Store interface {
	Get(ctx context.Context, key string) (Entry, bool, error)
	// Generation is read before a render and stored on its Entry, so the
	// store can tell a render that raced a purge of one of its tags.
	Generation(ctx context.Context) (uint64, error)
	Set(ctx context.Context, key string, entry Entry) error
	PurgeTags(ctx context.Context, tags []string) error
	Delete(ctx context.Context, key string) error
	Close() error
}

// OpenStore selects a cache driver. redisURL is used only by "redis".
func OpenStore(driver string, maxMB int, redisURL string) (Store, error) {
	switch driver {
	case "", "memory":
		if maxMB <= 0 {
			maxMB = 256
		}
		return NewMemoryStore(int64(maxMB) << 20), nil
	case "redis":
		return NewRedisStore(redisURL)
	case "off":
		return &OffStore{}, nil
	default:
		return nil, ErrUnknownDriver(driver)
	}
}

type ErrUnknownDriver string

func (e ErrUnknownDriver) Error() string { return "unknown page cache driver " + string(e) }

// OffStore disables caching while keeping the reverse proxy active. It still
// counts purges, so an answer that one overtook is not kept downstream. It
// keeps no tags, so every purge counts for every render.
type OffStore struct{ purges atomic.Uint64 }

func (*OffStore) Get(context.Context, string) (Entry, bool, error) { return Entry{}, false, nil }
func (s *OffStore) Generation(context.Context) (uint64, error)     { return s.purges.Load(), nil }
func (*OffStore) Set(context.Context, string, Entry) error         { return nil }
func (s *OffStore) PurgeTags(context.Context, []string) error {
	s.purges.Add(1)
	return nil
}
func (*OffStore) Delete(context.Context, string) error { return nil }
func (*OffStore) Close() error                         { return nil }

type memoryItem struct {
	key   string
	entry Entry
	size  int64
	lane  *memoryLane
}

// memoryLane is one byte-bounded LRU. Entries only evict others in their own lane.
type memoryLane struct {
	max  int64
	used int64
	lru  *list.List
}

// maxPurgedTags bounds the per-tag purge generations kept in memory. Past it
// they are dropped and purgeFloor rises to the current generation, so every
// render that started earlier is treated as purged.
const maxPurgedTags = 10000

// MemoryStore is a bounded LRU with a tag index. Purging marks entries purged
// and drops them from the tag index; the front door never serves a purged
// entry, even for stale-if-error, and it stays until the byte bound evicts it. Keys with a query string (resized images, public
// API queries) get a quarter of the budget, so a flood of distinct queries
// cannot evict pages and the total stays within maxBytes. Site searches take a
// quarter of that share as their own lane, shared with search page renders:
// anyone can mint new search keys, and they must not evict resized images or
// other API responses.
type MemoryStore struct {
	mu         sync.Mutex
	pages      memoryLane
	queries    memoryLane
	searches   memoryLane
	entries    map[string]*list.Element
	tags       map[string]map[string]struct{}
	generation uint64
	purgedAt   map[string]uint64
	purgeFloor uint64
}

func NewMemoryStore(maxBytes int64) *MemoryStore {
	if maxBytes <= 0 {
		maxBytes = 256 << 20
	}
	return &MemoryStore{
		pages:    memoryLane{max: maxBytes - maxBytes/4, lru: list.New()},
		queries:  memoryLane{max: maxBytes/4 - maxBytes/16, lru: list.New()},
		searches: memoryLane{max: maxBytes / 16, lru: list.New()},
		entries:  make(map[string]*list.Element),
		tags:     make(map[string]map[string]struct{}),
		purgedAt: make(map[string]uint64),
	}
}

func (s *MemoryStore) Generation(context.Context) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation, nil
}

func (s *MemoryStore) Get(_ context.Context, key string) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return Entry{}, false, nil
	}
	item := element.Value.(*memoryItem)
	item.lane.lru.MoveToFront(element)
	return item.entry.clone(), true, nil
}

func (s *MemoryStore) Set(_ context.Context, key string, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry = entry.clone()
	lane := &s.pages
	if strings.HasPrefix(key, publicAPISearchPath+"?") || isSearchPageKey(key) {
		lane = &s.searches
	} else if strings.Contains(key, "?") {
		lane = &s.queries
	}
	size := entrySize(key, entry)
	if size > lane.max {
		return nil
	}
	s.removeLocked(key)
	if s.purgedSinceLocked(entry) {
		// Rendered before a purge of one of its tags: keep it only as a purged
		// copy, never as fresh content and never indexed for a later purge.
		entry.Purged = true
		entry.Tags = nil
	}
	item := &memoryItem{key: key, entry: entry, size: size, lane: lane}
	element := lane.lru.PushFront(item)
	s.entries[key] = element
	lane.used += size
	for _, tag := range entry.Tags {
		if s.tags[tag] == nil {
			s.tags[tag] = make(map[string]struct{})
		}
		s.tags[tag][key] = struct{}{}
	}
	for lane.used > lane.max && lane.lru.Len() > 0 {
		s.removeLocked(lane.lru.Back().Value.(*memoryItem).key)
	}
	return nil
}

func (s *MemoryStore) purgedSinceLocked(entry Entry) bool {
	if entry.Generation < s.purgeFloor {
		return true
	}
	for _, tag := range entry.Tags {
		if s.purgedAt[tag] > entry.Generation {
			return true
		}
	}
	return false
}

func (s *MemoryStore) PurgeTags(_ context.Context, tags []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	if len(s.purgedAt)+len(tags) > maxPurgedTags {
		clear(s.purgedAt)
		s.purgeFloor = s.generation
	}
	for _, tag := range tags {
		s.purgedAt[tag] = s.generation
		for key := range s.tags[tag] {
			element, ok := s.entries[key]
			if !ok {
				continue
			}
			item := element.Value.(*memoryItem)
			item.entry.Purged = true
			s.untagLocked(item)
		}
		delete(s.tags, tag)
	}
	return nil
}

// Delete drops a key outright, stale copy included.
func (s *MemoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key)
	return nil
}

func (s *MemoryStore) Close() error { return nil }

func (s *MemoryStore) removeLocked(key string) {
	element, ok := s.entries[key]
	if !ok {
		return
	}
	item := element.Value.(*memoryItem)
	s.untagLocked(item)
	delete(s.entries, key)
	item.lane.lru.Remove(element)
	item.lane.used -= item.size
}

func (s *MemoryStore) untagLocked(item *memoryItem) {
	for _, tag := range item.entry.Tags {
		if paths := s.tags[tag]; paths != nil {
			delete(paths, item.key)
			if len(paths) == 0 {
				delete(s.tags, tag)
			}
		}
	}
	item.entry.Tags = nil
}

func entrySize(key string, entry Entry) int64 {
	size := int64(len(key) + len(entry.Body) + len(entry.ETag) + 128)
	for _, tag := range entry.Tags {
		size += int64(len(tag) + 16)
	}
	for key, values := range entry.Header {
		size += int64(len(key) + 16)
		for _, value := range values {
			size += int64(len(value))
		}
	}
	return size
}
