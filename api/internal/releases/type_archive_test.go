package releases_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
)

// An event becomes a post in a release: the event list loses it, the blog gets
// it, both lists are purged and its old address leads to the new one. The hidden
// tier does not become public with the post's field of the same name.
func TestReleaseMovesAnEntryToTheListOfItsNewType(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post", URLPattern: "/blog/{slug}", Fields: []model.Field{model.Text("venue"), model.Text("tier")}},
		model.Type{Key: "event", URLPattern: "/events/{slug}", Fields: []model.Field{model.Text("venue"), model.Text("tier").AdminOnly()}})
	in := content.Input{Type: "event", Slug: "launch", Lang: "en", Title: "Launch", Fields: json.RawMessage(`{"venue":"Hall","tier":"goldsecret"}`)}
	e := f.live(t, in)
	in.Type, in.Fields = "post", nil
	f.save(t, e.ID, in)
	r := f.releaseOf(t, e.ID)

	listed := func(typ string) []content.Entry {
		t.Helper()
		list, _, err := f.content.ListPublishedKeyset(t.Context(), "en", typ, 10, 0, nil, content.Fallback{})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if events, posts := listed("event"), listed("post"); len(events) != 1 || len(posts) != 0 {
		t.Fatalf("before the release: %d events and %d posts, want the event only", len(events), len(posts))
	}

	f.notify.Reset()
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if events := listed("event"); len(events) != 0 {
		t.Errorf("events after the release = %+v, want none", events)
	}
	posts := listed("post")
	if len(posts) != 1 || posts[0].ID != e.ID {
		t.Fatalf("posts after the release = %+v, want the entry", posts)
	}
	if got := string(f.content.PublicFields(posts[0])); !strings.Contains(got, "Hall") || strings.Contains(got, "goldsecret") {
		t.Errorf("public fields = %s, want the venue without the tier that was admin-only", got)
	}
	for _, tag := range []string{"list:event:en", "list:post:en", "entry:" + e.ID.String(), "redirects"} {
		if !slices.Contains(f.notify.Tags(), tag) {
			t.Errorf("published tags = %v, want %s", f.notify.Tags(), tag)
		}
	}
	var target string
	if err := f.pool.QueryRow(t.Context(), `SELECT target FROM redirects WHERE source_path = '/events/launch/'`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if target != "/blog/launch/" {
		t.Errorf("the old address leads to %s, want /blog/launch/", target)
	}
}

// A page pinned before events had a list at /events/ would hide that list.
func TestReleaseRefusesAPinAtTheListOfANewType(t *testing.T) {
	f := newReleaseFixture(t)
	page := model.Type{Key: "page", URLPattern: "/{slug}"}
	f.declare(t, page)
	e, err := f.content.Create(t.Context(), content.Input{Type: "page", Slug: "gatherings", Lang: "en", Title: "Gatherings"}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	r := f.releaseOf(t, e.ID)
	f.declare(t, page, model.Type{Key: "gathering", URLPattern: "/gatherings/{slug}"})

	_, err = f.store.Publish(t.Context(), r.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || !strings.Contains(conflict.Blockers[0].Reason, "content list") {
		t.Errorf("publish = %v, want the page refused for its address", err)
	}
}
