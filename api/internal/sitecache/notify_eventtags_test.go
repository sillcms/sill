package sitecache

import (
	"slices"
	"testing"

	"gocms/api/internal/deploy"
)

// An address purge drops only its addresses from the page cache, not the
// public API that every content publish purges.
func TestEventTagsKeepsAddressPurgeToItsPaths(t *testing.T) {
	path := deploy.PathTag("/about")
	if got := EventTags(deploy.PublishEvent{AddressPurge: true, Tags: []string{path}}); !slices.Equal(got, []string{path}) {
		t.Fatalf("address purge tags = %v, want [%s]", got, path)
	}
	if got := EventTags(deploy.PublishEvent{AddressPurge: true, Tags: []string{path, "entry:1"}}); !slices.Contains(got, publicAPITag) {
		t.Fatalf("content publish tags = %v, want %s included", got, publicAPITag)
	}
}
