package content_test

import (
	"encoding/json"
	"testing"

	"gocms/api/internal/content"
)

func TestEntryEventFor(t *testing.T) {
	published := content.Entry{Status: "published", Type: "post", Slug: "a", Lang: "en", Title: "A", Body: json.RawMessage(`[]`)}
	draft := published
	draft.Status = "draft"
	retitled := published
	retitled.Title = "B"
	moved := published
	moved.Slug = "b"
	trashed := published
	trashed.Status = "trash"
	editedDraft := draft
	editedDraft.Title = "B"

	tests := []struct {
		name          string
		before, after content.Entry
		deleted       bool
		want          string
	}{
		{"publish", draft, published, false, content.EventPublished},
		{"unpublish", published, draft, false, content.EventUnpublished},
		{"trash", published, trashed, false, content.EventUnpublished},
		{"retitle", published, retitled, false, content.EventUpdated},
		{"move", published, moved, false, content.EventUpdated},
		{"no public change", published, published, false, ""},
		{"draft edit", draft, editedDraft, false, ""},
		{"delete published", published, published, true, content.EventDeleted},
		{"delete draft", draft, draft, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := content.EntryEventFor(tt.before, tt.after, tt.deleted); got != tt.want {
				t.Errorf("EntryEventFor = %q, want %q", got, tt.want)
			}
		})
	}
}
