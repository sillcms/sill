// Package sitecache implements the public front door: managed redirects, a
// host-agnostic page cache, stale-if-error and reverse proxying to Astro.
package sitecache

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// Entry is one rendered HTML page. Purged and expired entries are retained by
// stores when possible so the front door can serve them stale-if-error.
type Entry struct {
	Body      []byte
	Header    map[string][]string
	Tags      []string
	ETag      string
	StoredAt  time.Time
	ExpiresAt time.Time
	Purged    bool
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

// Store is the cache-driver interface. It deliberately uses serializable
// values rather than memory-only internals so a Redis driver can implement the
// same contract later.
type Store interface {
	Get(ctx context.Context, key string) (Entry, bool, error)
	Set(ctx context.Context, key string, entry Entry) error
	PurgeTags(ctx context.Context, tags []string) error
	Delete(ctx context.Context, key string) error
	Close() error
}

// OpenStore selects a cache driver. "redis" is intentionally not implemented
// yet; the interface above is the seam for it.
func OpenStore(driver string, maxMB int) (Store, error) {
	switch driver {
	case "", "memory":
		if maxMB <= 0 {
			maxMB = 256
		}
		return NewMemoryStore(int64(maxMB) << 20), nil
	case "off":
		return OffStore{}, nil
	default:
		return nil, ErrUnknownDriver(driver)
	}
}

type ErrUnknownDriver string

func (e ErrUnknownDriver) Error() string { return "unknown page cache driver " + string(e) }

// OffStore disables caching while keeping the reverse proxy active.
type OffStore struct{}

func (OffStore) Get(context.Context, string) (Entry, bool, error) { return Entry{}, false, nil }
func (OffStore) Set(context.Context, string, Entry) error         { return nil }
func (OffStore) PurgeTags(context.Context, []string) error        { return nil }
func (OffStore) Delete(context.Context, string) error             { return nil }
func (OffStore) Close() error                                     { return nil }

type memoryItem struct {
	key   string
	entry Entry
	size  int64
}

// MemoryStore is a bounded LRU with a tag index. Purging marks entries stale
// instead of deleting them, so they remain available for stale-if-error until
// the byte bound evicts them.
type MemoryStore struct {
	mu      sync.Mutex
	max     int64
	used    int64
	lru     *list.List
	entries map[string]*list.Element
	tags    map[string]map[string]struct{}
}

func NewMemoryStore(maxBytes int64) *MemoryStore {
	if maxBytes <= 0 {
		maxBytes = 256 << 20
	}
	return &MemoryStore{
		max:     maxBytes,
		lru:     list.New(),
		entries: make(map[string]*list.Element),
		tags:    make(map[string]map[string]struct{}),
	}
}

func (s *MemoryStore) Get(_ context.Context, key string) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return Entry{}, false, nil
	}
	s.lru.MoveToFront(element)
	return element.Value.(*memoryItem).entry.clone(), true, nil
}

func (s *MemoryStore) Set(_ context.Context, key string, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry = entry.clone()
	size := entrySize(key, entry)
	if size > s.max {
		return nil
	}
	s.removeLocked(key)
	item := &memoryItem{key: key, entry: entry, size: size}
	element := s.lru.PushFront(item)
	s.entries[key] = element
	s.used += size
	for _, tag := range entry.Tags {
		if s.tags[tag] == nil {
			s.tags[tag] = make(map[string]struct{})
		}
		s.tags[tag][key] = struct{}{}
	}
	for s.used > s.max && s.lru.Len() > 0 {
		oldest := s.lru.Back()
		if oldest == nil {
			break
		}
		s.removeLocked(oldest.Value.(*memoryItem).key)
	}
	return nil
}

func (s *MemoryStore) PurgeTags(_ context.Context, tags []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tag := range tags {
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
	s.lru.Remove(element)
	s.used -= item.size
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
