package content

import (
	"fmt"
	"testing"
)

func TestDiffBlocks(t *testing.T) {
	blocks := func(names ...string) []any {
		out := make([]any, 0, len(names))
		for _, n := range names {
			out = append(out, map[string]any{"_type": "block", "name": n})
		}
		return out
	}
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
		recorded, current []any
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
