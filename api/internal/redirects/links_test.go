package redirects

import (
	"regexp"
	"testing"
)

// The expression only gathers candidates, so it must match every path the
// pattern does.
func TestPatternExpressionMatchesWhatThePatternDoes(t *testing.T) {
	for _, c := range []struct {
		source, path string
		want         bool
	}{
		{"/from/:slug", "/from/a", true},
		{"/from/:slug", "/from/a/", true},
		{"/from/:slug", "/from/a/b", false},
		{"/from/:slug/", "/from/a", true},
		{"/:year/x.y/:slug/", "/2020/x.y/a/", true},
		{"/:year/x.y/:slug/", "/2020/xzy/a/", false},
		{"/old/*", "/old/", true},
		{"/old/*", "/old", true},
		{"/old/*", "/old/a/b/", true},
		{"/old/*", "/older/a/", false},
	} {
		p, ok := parseSource(c.source)
		if !ok {
			t.Fatalf("%s does not parse", c.source)
		}
		if got := regexp.MustCompile(`^` + p.regexp() + `$`).MatchString(c.path); got != c.want {
			t.Errorf("%s matches %s = %v, want %v", c.source, c.path, got, c.want)
		}
	}
}
