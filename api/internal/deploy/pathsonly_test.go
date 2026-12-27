package deploy

import (
	"context"
	"testing"
)

func TestPathsOnly(t *testing.T) {
	for _, tc := range []struct {
		addressPurge bool
		tags         []string
		want         bool
	}{
		{false, nil, false},
		{true, nil, true},
		{true, []string{PathTag("/about")}, true},
		{true, []string{PathTag("/about"), PathTag("/blog/hello")}, true},
		{true, []string{PathTag("/about"), "entry:1"}, false},
		{false, []string{PathTag("/about")}, false},
		{false, []string{"site"}, false},
	} {
		if got := (PublishEvent{AddressPurge: tc.addressPurge, Tags: tc.tags}).PathsOnly(); got != tc.want {
			t.Errorf("PathsOnly(%v, %v) = %v, want %v", tc.addressPurge, tc.tags, got, tc.want)
		}
	}
}

// An address purge changes no content, so it builds no static site; a publish
// carrying a content tag still does.
func TestAddressPurgeSkipsStaticBuild(t *testing.T) {
	// No pool: a build that starts fails at once.
	static := &StaticPublisher{Active: func(context.Context, RowQuerier) (bool, error) { return true, nil }}
	purge := PublishEvent{AddressPurge: true, Tags: []string{PathTag("/about")}}
	if err := static.Publish(t.Context(), purge); err != nil {
		t.Fatalf("static publish for an address purge = %v, want no build", err)
	}
	change := PublishEvent{AddressPurge: true, Tags: []string{PathTag("/about"), "entry:1"}}
	if err := static.Publish(t.Context(), change); err == nil {
		t.Fatal("static publish for a content change did not try to build")
	}
}
