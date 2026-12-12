package deploy

import "testing"

func TestSafePagePathRefusesSpoofingCharacters(t *testing.T) {
	for _, path := range []string{
		"/a\u202elmth.x/index.html", // right-to-left override
		"/a\u200b/index.html",       // zero-width space
		"/\\evil.test/index.html",
		"/a\\b/index.html",
	} {
		if got := safePagePath(path); got != "" {
			t.Errorf("safePagePath(%q) = %q, want empty", path, got)
		}
	}
	if got := safePagePath("/posts/hello/index.html"); got != "/posts/hello/index.html" {
		t.Errorf("safePagePath kept %q, want the plain path", got)
	}
}
