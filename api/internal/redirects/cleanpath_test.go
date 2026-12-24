package redirects

import (
	"errors"
	"testing"
)

func TestCleanPath(t *testing.T) {
	for path, want := range map[string]string{
		"/":                          "/",
		"/blog/hello/":               "/blog/hello/",
		"/blog/hello.md":             "/blog/hello.md",
		"//":                         "/",
		"///a////b//":                "/a/b/",
		`/a\b\\c`:                    "/a/b/c",
		"/a%2Fb%2fc%5Cd%5ce/":        "/a/b/c/d/e/",
		"/a/%2F%5C/b":                "/a/b",
		"/%D7%A9%D7%9C%D7%95%D7%9D/": "/%D7%A9%D7%9C%D7%95%D7%9D/",
		"/%d7%a9//x/":                "/%d7%a9/x/",
		"/really%3F/":                "/really%3F/",
		"/a%252Fb/":                  "/a%252Fb/",
		"/a%2":                       "/a%2",
		"/a//%2":                     "/a/%2",
		"/a%":                        "/a%",
	} {
		if got := CleanPath(path); got != want {
			t.Errorf("CleanPath(%q) = %q, want %q", path, got, want)
		}
		if again := CleanPath(want); again != want {
			t.Errorf("CleanPath(%q) = %q, want it unchanged", want, again)
		}
	}
}

func TestCleanPathOfACleanPathDoesNotAllocate(t *testing.T) {
	path := "/blog/%D7%A9%D7%9C%D7%95%D7%9D/hello/"
	if allocs := testing.AllocsPerRun(100, func() { _ = CleanPath(path) }); allocs != 0 {
		t.Fatalf("allocations = %v, want 0", allocs)
	}
}

// The check an editor sees follows what the front door does with such a path.
func TestFollowIncludesTheRedirectToTheCleanPath(t *testing.T) {
	table := NewTable([]Redirect{
		{SourcePath: "/old/", Target: "/new/", Status: 301},
		{SourcePath: "/own//rule/", Target: "/new/", Status: 301},
	})
	for path, want := range map[string][]string{
		"/old//":       {"/old/", "/new/"},
		"/a%2Fb":       {"/a/b", "/a/b/"},
		"/own//rule/":  {"/new/"},
		"/own///rule/": {"/own/rule/"},
	} {
		hops, loop := table.Follow(path)
		if loop || len(hops) != len(want) {
			t.Fatalf("Follow(%q) = %+v loop %v, want %v", path, hops, loop, want)
		}
		for i, hop := range hops {
			if hop.Target != want[i] {
				t.Errorf("Follow(%q) hop %d = %q, want %q", path, i, hop.Target, want[i])
			}
		}
	}
	err := checkLoop(nil, [16]byte{}, Input{SourcePath: "/x/", Target: "/x//", Status: 301})
	if _, ok := errors.AsType[ValidationError](err); !ok {
		t.Fatalf("a target the front door sends back to its source: err = %v, want a ValidationError", err)
	}
}
