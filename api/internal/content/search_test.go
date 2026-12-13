package content

import (
	"errors"
	"testing"
)

func TestParseSearchMode(t *testing.T) {
	for _, raw := range []string{"", "keyword"} {
		if got, err := ParseSearchMode(raw); err != nil || got != SearchKeyword {
			t.Errorf("ParseSearchMode(%q) = %q, %v; want keyword", raw, got, err)
		}
	}
	for _, raw := range []string{"semantic", "hybrid", "KEYWORD"} {
		_, err := ParseSearchMode(raw)
		var verr ValidationError
		if !errors.As(err, &verr) || verr.Field != "mode" {
			t.Errorf("ParseSearchMode(%q) error = %v, want a ValidationError on mode", raw, err)
		}
	}
}

func TestClampSearchLimit(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{-1, 20}, {0, 20}, {1, 1}, {100, 100}, {101, 100}, {5000, 100},
	} {
		if got := ClampSearchLimit(tc.in); got != tc.want {
			t.Errorf("ClampSearchLimit(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
