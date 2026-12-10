package content

import (
	"fmt"
	"testing"
	"time"
)

func TestDiffBlocks(t *testing.T) {
	blocks := func(names ...string) []string { return names }
	format := func(changes []BlockChange) string {
		s := ""
		for _, c := range changes {
			s += c.Change
			if c.Index != nil {
				s += fmt.Sprintf(" i%d", *c.Index)
			}
			if c.RecordedIndex != nil {
				s += fmt.Sprintf(" r%d", *c.RecordedIndex)
			}
			s += ";"
		}
		return s
	}
	for _, tc := range []struct {
		name              string
		recorded, current []string
		want              string
	}{
		{"same", blocks("a", "b"), blocks("a", "b"), ""},
		{"removed in the middle", blocks("a", "b", "c"), blocks("a", "c"), "removed r1;"},
		{"added at the start", blocks("a"), blocks("x", "a"), "added i0;"},
		{"two edits, one removal", blocks("a", "b", "c", "d"), blocks("a", "B", "C"), "changed i1 r1;changed i2 r2;removed r3;"},
		{"from empty", nil, blocks("a"), "added i0;"},
	} {
		if got := format(diffBlocks(tc.recorded, tc.current)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A body of many thousands of blocks must not build a table of every pair.
func TestDiffBlocksStaysBoundedOnLargeBodies(t *testing.T) {
	const n = 50_000
	recorded := make([]string, n)
	current := make([]string, n)
	for i := range recorded {
		recorded[i] = "divider"
		current[i] = "divider"
	}
	current[10], current[n-10] = "first", "last"
	start := time.Now()
	changes := diffBlocks(recorded, current)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("diff of %d blocks took %v", n, elapsed)
	}
	if len(changes) != 2 || *changes[0].Index != 10 || *changes[1].Index != n-10 || changes[0].Change != BlockChanged {
		t.Fatalf("changes = %+v, want blocks 10 and %d changed", changes, n-10)
	}
	if got := diffBlocks(recorded, recorded); len(got) != 0 {
		t.Fatalf("identical bodies: %d changes, want none", len(got))
	}
}
