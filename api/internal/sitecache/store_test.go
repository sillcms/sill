package sitecache

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestMemoryStoreLRUByteBound(t *testing.T) {
	store := NewMemoryStore(800) // a 600-byte page lane: room for two entries
	now := time.Now()
	entry := func(body byte) Entry {
		return Entry{
			Body:      bytes.Repeat([]byte{body}, 100),
			Header:    map[string][]string{"Content-Type": {"text/html"}},
			StoredAt:  now,
			ExpiresAt: now.Add(time.Minute),
		}
	}
	ctx := context.Background()
	if err := store.Set(ctx, "/one/", entry('1')); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "/two/", entry('2')); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(ctx, "/one/"); !ok {
		t.Fatal("/one/ missing before LRU pressure")
	}
	if err := store.Set(ctx, "/three/", entry('3')); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(ctx, "/two/"); ok {
		t.Fatal("/two/ still present after LRU bound evicted the oldest entry")
	}
	if _, ok, _ := store.Get(ctx, "/one/"); !ok {
		t.Fatal("/one/ evicted even though it was most recently used")
	}
}

func TestCommentsTagPurgesOnlyPagesCarryingIt(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := context.Background()
	const tagged = "comments:00000000-0000-4000-8000-000000000001"
	const otherTag = "comments:00000000-0000-4000-8000-000000000002"
	page := func(body string, tags []string) Entry {
		return Entry{Body: []byte(body), Header: map[string][]string{"Content-Type": {"text/html"}}, Tags: tags}
	}
	if err := store.Set(ctx, "/comments-one/", page("one", []string{tagged})); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "/comments-two/", page("two", []string{otherTag})); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeTags(ctx, []string{tagged}); err != nil {
		t.Fatal(err)
	}
	one, ok, err := store.Get(ctx, "/comments-one/")
	if err != nil || !ok || !one.Purged {
		t.Fatalf("page with the purged comments tag = %+v ok %v err %v, want purged", one, ok, err)
	}
	two, ok, err := store.Get(ctx, "/comments-two/")
	if err != nil || !ok || two.Purged {
		t.Fatalf("page with another comments tag = %+v ok %v err %v, want still fresh", two, ok, err)
	}
}

func TestOffStoreNeverCaches(t *testing.T) {
	store := &OffStore{}
	ctx := context.Background()
	if err := store.Set(ctx, "/x/", Entry{Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Get(ctx, "/x/"); err != nil || ok {
		t.Fatalf("off store get = ok %v err %v, want miss", ok, err)
	}
	if err := store.PurgeTags(ctx, []string{"site"}); err != nil {
		t.Fatal(err)
	}
}
