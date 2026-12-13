package deploy

import "testing"

func TestPathTag(t *testing.T) {
	for in, want := range map[string]string{
		"/":           "path:/",
		"/about":      "path:/about",
		"/about/":     "path:/about",
		"/a b,c":      "path:/a%20b%2Cc",
		"/caf%C3%A9/": "path:/caf%C3%A9",
		"/café":       "path:/caf%C3%A9",
	} {
		if got := PathTag(in); got != want {
			t.Errorf("PathTag(%q) = %q, want %q", in, got, want)
		}
	}
}
