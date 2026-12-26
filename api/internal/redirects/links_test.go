package redirects

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// A lookup visits only some of the patterns, and must pick the one that wins
// when each is tried.
func TestLookupPicksTheWinnerOfAllPatterns(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	path := func(segments ...string) string {
		var b strings.Builder
		for range 1 + random.IntN(4) {
			b.WriteString("/" + segments[random.IntN(len(segments))])
		}
		return b.String()
	}
	matched := 0
	for range 300 {
		var list []Redirect
		for i := range 25 {
			source := path("a", "b", "", ":x", ":y")
			if random.IntN(3) == 0 {
				source += "/*"
			}
			if p, ok := parseSource(source); ok && p.isPattern() && !slices.ContainsFunc(list, func(r Redirect) bool { return r.SourcePath == source }) {
				list = append(list, Redirect{SourcePath: source, Target: fmt.Sprintf("/to-%d/", i), Status: 301})
			}
		}
		table := NewTable(list)
		for range 40 {
			p := path("a", "b", "c", "", ":", ":x")
			var want sourcePattern
			for _, r := range list {
				rule, _ := parseSource(r.SourcePath)
				if _, ok := rule.match(p); ok && (want.source == "" || wins(rule, want)) {
					want = rule
				}
			}
			got, _, ok := table.Lookup(p)
			if ok {
				matched++
			}
			if ok != (want.source != "") || got.SourcePath != want.source {
				t.Fatalf("%s of %+v = %q, want %q", p, list, got.SourcePath, want.source)
			}
		}
	}
	if matched < 1000 {
		t.Errorf("only %d paths matched a pattern", matched)
	}
}

func wins(a, b sourcePattern) bool {
	if a.literalLen != b.literalLen {
		return a.literalLen > b.literalLen
	}
	if a.splat != b.splat {
		return b.splat
	}
	return a.source < b.source
}

// The patterns share no literal start, so all of them begin at one parameter.
func TestLookupDoesNotSlowDownWithThePatterns(t *testing.T) {
	var list []Redirect
	for i := range 20000 {
		list = append(list, Redirect{SourcePath: fmt.Sprintf("/:lang/old-%d/*", i), Target: "/new/", Status: 301})
	}
	table := NewTable(list)
	start := time.Now()
	for i := range 20000 {
		if r, _, ok := table.Lookup(fmt.Sprintf("/en/old-%d/a/", i)); !ok || r.SourcePath != list[i].SourcePath {
			t.Fatalf("path %d = %q, %v", i, r.SourcePath, ok)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%d lookups in %d patterns took over 5 s", i+1, len(list))
		}
	}
}

// "a%2Ehtml" is the file name a.html, which the site adds no slash to, so a rule
// for "/a.html/" does not apply there.
func TestOnceReadsAPathAsFollowDoes(t *testing.T) {
	table := NewTable([]Redirect{{SourcePath: "/a.html/", Target: "/to/", Status: 301}})
	for _, path := range []string{"/a.html", "/a%2Ehtml", "/a%2ehtml"} {
		hops, _ := table.Follow(path)
		r, _, ok := table.Once(path)
		if ok || len(hops) != 0 {
			t.Errorf("%s: Once = %q, %v; Follow = %+v; want no rule", path, r.SourcePath, ok, hops)
		}
	}
}

// The site can redirect twice before a rule applies: to the path with its
// slashes joined, and from there to the trailing slash.
func TestOnceFollowsEachOfTheSitesOwnRedirects(t *testing.T) {
	table := NewTable([]Redirect{{SourcePath: "/old/moved/", Target: "/to/", Status: 301}})
	for _, path := range []string{"/old//moved", "/old%2Fmoved", "/x/../old/%09/moved", "/old/%2F../old//moved"} {
		if hops, _ := table.Follow(path); len(hops) != 3 || hops[2].Rule.Target != "/to/" {
			t.Fatalf("%s: Follow = %+v, want the rule after two of the site's redirects", path, hops)
		}
		if _, target, ok := table.Once(path); !ok || target != "/to/" {
			t.Errorf("%s: Once = %q, %v; want /to/", path, target, ok)
		}
	}
}

// Each time a path is read, its escaped letters are written out in a new string.
func TestOnceReadsAPathOnce(t *testing.T) {
	table := NewTable([]Redirect{{SourcePath: "/old/", Target: "/new/", Status: 301}})
	if allocs := testing.AllocsPerRun(100, func() { _, _, _ = table.Once("/%61bout/") }); allocs != 1 {
		t.Errorf("Once allocates %v times, want 1", allocs)
	}
}
