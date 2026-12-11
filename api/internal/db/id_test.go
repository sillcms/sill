package db

import (
	"bytes"
	"testing"
)

// TestNewIDSortsInCreationOrder checks that IDs created one after another
// compare in creation order byte by byte, which is how PostgreSQL orders uuid
// values, including IDs created within the same millisecond.
func TestNewIDSortsInCreationOrder(t *testing.T) {
	prev, err := NewID()
	if err != nil {
		t.Fatalf("NewID: %v", err)
	}
	if got := prev.Version(); got != 7 {
		t.Fatalf("version = %d, want 7", got)
	}
	for i := range 1000 {
		next, err := NewID()
		if err != nil {
			t.Fatalf("NewID: %v", err)
		}
		if bytes.Compare(prev[:], next[:]) >= 0 {
			t.Fatalf("id %d: %s does not sort after %s", i, next, prev)
		}
		if prev.String() >= next.String() {
			t.Fatalf("id %d: text %s does not sort after %s", i, next, prev)
		}
		prev = next
	}
}
