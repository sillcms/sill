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

func TestPagePath(t *testing.T) {
	for want, spellings := range map[string][]string{
		"/":                  {"/", "/.", "/..", "/%2e%2E", "/a/..", "/%0A"},
		"/about/":            {"/%61bout/", "/%61%62%6F%75%74/", "/./about/", "/x/../about/", "/../about/", "/about/.", "/about/x/..", "/about%09/", "/a%0db%0Aout/", "/x/.%09./about/", "/%FF/../about%09/"},
		"/x/b/":              {"/x/%09./../b/", "/x/%2e%09/%2e%2E/b/"},
		"/50%/":              {"/x/../50%/"},
		"/Az09-._~":          {"/%41%7a%30%39%2D%2e%5F%7e"},
		"/%D7%A9/":           {"/ש/", "/%d7%a9/", "/%d7\xa9/", "/%D7%A9%09/"},
		"/what%3F/":          {"/what%3f/", "/wh%61t%3F/"},
		"/a%2Cb,c%21!/":      {"/%61%2cb,c%21!/"},
		"/%22%3C%5E%7C%5C/":  {`/"<^|\/`, "/%22%3c%5e%7c%5c/"},
		"/a//b/":             {"/a//b/", "/a/%09/b/", "/a//x/../b/"},
		"/...":               {"/..%2e"},
		"/.well-known/x":     {"/%2ewell-known/x"},
		"/a%2541/":           {"/%61%2541/", "/a%25%0941/"},
		"/%6%0961bout/":      {"/%6%0961bout/"},
		"/50%/a/":            {"/50%/%61/"},
		"/50%/%D7%A9/":       {"/50%/ש/", "/50%/%d7%a9/"},
		"/%2561bout/":        {"/%%36%31bout/", "/%6%31bout/", "/%%361bout/", "/%25%36%31bout/"},
		"/%D7%09/":           {"/%d7%09/"},
		"/a%0B%00%7F%20%2F/": {"/%61%0b%00%7f%20%2f/"},
	} {
		for _, path := range append(spellings, want) {
			if got := PagePath(path); got != want {
				t.Errorf("PagePath(%q) = %q, want %q", path, got, want)
			}
		}
	}
}

// Each part stands for the text beside it, so two paths are one page exactly
// when their parts spell the same text.
func TestPagePathsAreEqualOnlyForOnePage(t *testing.T) {
	parts := [][2]string{
		{"a", "a"}, {"%61", "a"}, {"A", "A"}, {"%41", "A"}, {"1", "1"}, {"%31", "1"}, {"/", "/"}, {"%2F", "[/]"}, {"%2f", "[/]"},
		{"%09", ""}, {"%0A", ""}, {"%0d", ""}, {"%0B", "[vt]"}, {"%00", "[nul]"}, {"%20", "[space]"},
		{"%3F", "[?]"}, {"%3f", "[?]"}, {"%23", "[#]"}, {"%25", "[%]"}, {",", ","}, {"%2C", "[,]"}, {"!", "!"}, {"%21", "[!]"},
		{"ש", "ש"}, {"%d7%a9", "ש"}, {"%D7%a9", "ש"}, {"é", "é"}, {"%C3%A9", "é"}, {"|", "|"}, {"%7c", "|"},
	}
	texts, paths := map[string]string{}, map[string]string{}
	var check func(path, text string, depth int)
	check = func(path, text string, depth int) {
		page := PagePath(path)
		if other, ok := texts[page]; ok && other != text {
			t.Fatalf("PagePath(%q) = %q, which is also the page of %q", path, page, other)
		}
		if other, ok := paths[text]; ok && other != page {
			t.Fatalf("PagePath(%q) = %q, want %q as for its other spellings", path, page, other)
		}
		texts[page], paths[text] = text, page
		if again := PagePath(page); again != page {
			t.Fatalf("PagePath(%q) = %q, want it unchanged", page, again)
		}
		if depth == 0 {
			return
		}
		for _, part := range parts {
			check(path+part[0], text+part[1], depth-1)
		}
	}
	check("/", "/", 3)
}

func TestPagePathOfAPageDoesNotAllocate(t *testing.T) {
	path := "/blog/%D7%A9%D7%9C%D7%95%D7%9D/hello/"
	if allocs := testing.AllocsPerRun(100, func() { _ = PagePath(path) }); allocs != 0 {
		t.Fatalf("allocations = %v, want 0", allocs)
	}
}

func TestLookupIgnoresHowCharactersAreEncoded(t *testing.T) {
	const encoded, letters = "/%D7%A9%D7%9C%D7%95%D7%9D/", "/שלום/"
	for _, tc := range []struct {
		name  string
		rules []Redirect
		path  string
		want  string
	}{
		{"source in letters", []Redirect{{SourcePath: letters, Target: "/new/", Status: 301}}, encoded, "/new/"},
		{"source in small escapes", []Redirect{{SourcePath: "/%d7%a9%d7%9c%d7%95%d7%9d/", Target: "/new/", Status: 301}}, encoded, "/new/"},
		{"path in letters", []Redirect{{SourcePath: encoded, Target: "/new/", Status: 301}}, letters, "/new/"},
		{"pattern in letters", []Redirect{{SourcePath: "/שלום/:slug/", Target: "/new/:slug/", Status: 301}}, encoded + "a/", "/new/a/"},
		{"both sources", []Redirect{{SourcePath: encoded, Target: "/first/", Status: 301}, {SourcePath: letters, Target: "/second/", Status: 301}}, encoded, "/first/"},
		{"both sources, other order", []Redirect{{SourcePath: letters, Target: "/second/", Status: 301}, {SourcePath: encoded, Target: "/first/", Status: 301}}, encoded, "/first/"},
		{"an editor's source over an import's", []Redirect{{SourcePath: encoded, Target: "/import/", Status: 301, OnlyWhenMissing: true}, {SourcePath: letters, Target: "/editor/", Status: 301}}, encoded, "/editor/"},
		{"an editor's source over an import's, other order", []Redirect{{SourcePath: letters, Target: "/editor/", Status: 301}, {SourcePath: encoded, Target: "/import/", Status: 301, OnlyWhenMissing: true}}, encoded, "/editor/"},
		{"both patterns", []Redirect{{SourcePath: "/%d7%a9/*", Target: "/second/", Status: 301}, {SourcePath: "/%D7%A9/*", Target: "/first/", Status: 301}}, "/%D7%A9/a/", "/first/"},
		{"target is the source in escapes", []Redirect{{SourcePath: letters, Target: encoded, Status: 301}}, encoded, ""},
		{"escaped question mark", []Redirect{{SourcePath: "/what?", Target: "/new/", Status: 301}}, "/what%3F", ""},
		{"escaped tab", []Redirect{{SourcePath: "/a%09/", Target: "/new/", Status: 301}}, "/a/", ""},
	} {
		if _, target, _ := NewTable(tc.rules).Lookup(tc.path); target != tc.want {
			t.Errorf("%s: Lookup(%q) = %q, want %q", tc.name, tc.path, target, tc.want)
		}
	}
	err := checkLoop([]Redirect{{SourcePath: "/b/", Target: encoded, Status: 301}}, [16]byte{}, Input{SourcePath: letters, Target: "/b/", Status: 301})
	if _, ok := errors.AsType[ValidationError](err); !ok {
		t.Errorf("a loop through another spelling: err = %v, want a ValidationError", err)
	}
}

// The front door looks a rule up for the path as it was sent and then for its
// page, so a target can lead back through either.
func TestSaveRefusesALoopThroughAnySpelling(t *testing.T) {
	stored := func(source, target string) []Redirect {
		return []Redirect{{ID: [16]byte{1}, SourcePath: source, Target: target, Status: 301}}
	}
	for _, tc := range []struct {
		source, target string
		list           []Redirect
		loops          bool
	}{
		{"/self/", "/self%09/", nil, true},
		{"/self/", "/%0Aself%0d/?a=1", nil, true},
		{"/self/", "/x/../self/", nil, true},
		{"/self/", "/x/.%09./self/", nil, true},
		{"/typo%09/", "/x/../typo%09/", nil, true},
		{"/old/*", "/old%09/:splat", nil, true},
		{"/a/", "/b%09/", stored("/b/", "/a/"), true},
		{"/a/", "/x/../b/", stored("/b/", "/a/"), true},
		{"/b/", "/a/", stored("/a/", "/b%09/"), true},
		{"/a/b/", "/a/%09/b/", nil, true},
		{"/self/", "/50%/%2e%2e/self/", nil, true},
		{"/50%/a/", "/50%/%61/", nil, true},
		{"/50%/%D7%A9/", "/50%/ש/", nil, true},
		{"/a/", "/50%/%62/", stored("/50%/b/", "/a/"), true},
		{"/50%-off/", "/sale/", nil, false},
		{"/typo%09/", "/typo/", nil, false},
		{"/typo%09/", "/new/", stored("/new/", "/typo/"), false},
		{"/self/", "/self%2C/", nil, false},
	} {
		in := Input{SourcePath: tc.source, Target: tc.target, Status: 301}
		err := in.validate()
		if err == nil {
			err = checkLoop(tc.list, [16]byte{}, in)
		}
		if v, ok := errors.AsType[ValidationError](err); ok != tc.loops || ok && v.Field != "target" {
			t.Errorf("save %s to %s beside %v: err = %v, want refused %v", tc.source, tc.target, tc.list, err, tc.loops)
		}
	}
}

func TestEscapedTwice(t *testing.T) {
	for path, want := range map[string]bool{
		"/%2561bout/": true, "/abou%2574/": true, "/a%25%34%31/": true, "/a%25%0941/": true, "/a%252541/": true,
		"/%%36%31bout/": true, "/%25ff": true, "/a%252Fb/": true, "/%2525": true,
		"/about/": false, "/%61bout/": false, "/50%25/": false, "/50%25-off/": false, "/50%25of/": false, "/%254": false,
		"/50%/": false, "/%D7%A9/": false, "/25/": false,
	} {
		if got := EscapedTwice(PagePath(path)); got != want {
			t.Errorf("EscapedTwice for %s = %v, want %v", path, got, want)
		}
	}
}

// No visitor gets past an address that is escaped twice, so a chain ends there
// and a rule for it would never apply.
func TestARuleForAnAddressEscapedTwice(t *testing.T) {
	for _, source := range []string{"/a%2541/", "/a%2541/*", "/%%34%31/"} {
		err := Input{SourcePath: source, Target: "/new/", Status: 301}.validate()
		if v, ok := errors.AsType[ValidationError](err); !ok || v.Field != "source_path" {
			t.Errorf("a rule for %s: err = %v, want a ValidationError for source_path", source, err)
		}
	}
	table := NewTable([]Redirect{
		{SourcePath: "/start/", Target: "/a%2541/", Status: 301},
		{SourcePath: "/a%2541/", Target: "/start/", Status: 301},
	})
	if hops, loop := table.Follow("/start/"); loop || len(hops) != 1 {
		t.Errorf("Follow(/start/) = %+v loop %v, want the one redirect", hops, loop)
	}
	if r, _, ok := table.lookupRequest("/a%2541/"); ok {
		t.Errorf("the rule for a visitor to /a%%2541/ = %+v, want none", r)
	}
}
