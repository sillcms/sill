package content_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// movedLater makes a published entry whose scheduled change, or release, gives
// it the returned slug. stop calls that off.
func (f scheduledFixture) movedLater(t *testing.T, form string) (e content.Entry, slug string, stop func()) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	slug = "later-" + uuid.NewString()[:8]
	e, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "today-" + uuid.NewString()[:8], Lang: "en", Title: "Moves"}, f.editor)
	must(err)
	_, err = f.store.SetStatusAs(ctx, e.ID, "published", nil, f.editor)
	must(err)
	in := f.input(e, "Moves")
	in.Slug = slug
	_, err = f.store.Save(ctx, e.ID, in, f.editor, content.SaveOptions{})
	must(err)
	at := time.Now().Add(time.Hour)
	if form == "scheduled change" {
		_, err = f.store.ScheduleDraft(ctx, e.ID, at, f.editor)
		must(err)
		return e, slug, func() { t.Helper(); _, err := f.store.DiscardDraft(ctx, e.ID, f.version(t, e.ID), f.editor); must(err) }
	}
	r, err := f.releases.Create(ctx, "Move", f.editor)
	must(err)
	_, _, err = f.releases.AddEntry(ctx, r.ID, e.ID, f.editor)
	must(err)
	_, err = f.releases.Schedule(ctx, r.ID, at, nil, f.editor)
	must(err)
	return e, slug, func() { t.Helper(); _, err := f.releases.Unschedule(ctx, r.ID, f.editor); must(err) }
}

// A scheduled change keeps the address it moves to, so another entry cannot
// take it and make the scheduled publish fail.
func TestScheduledMoveReservesItsAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			ctx := t.Context()
			_, slug, stop := f.movedLater(t, form)
			taking := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Takes it"}
			if _, err := f.store.Create(ctx, taking, f.author); !errors.Is(err, db.ErrConflict) {
				t.Errorf("create at the reserved address = %v, want a conflict", err)
			}
			for _, status := range []string{"draft", "published"} {
				other, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "other-" + uuid.NewString()[:8], Lang: "en", Title: "Other"}, f.editor)
				if err != nil {
					t.Fatal(err)
				}
				if status == "published" {
					if _, err := f.store.SetStatusAs(ctx, other.ID, status, nil, f.editor); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.store.Save(ctx, other.ID, taking, f.editor, content.SaveOptions{}); !errors.Is(err, db.ErrConflict) {
					t.Errorf("move a %s entry to the reserved address = %v, want a conflict", status, err)
				}
			}
			stop()
			if _, err := f.store.Create(ctx, taking, f.author); err != nil {
				t.Errorf("create after the schedule was called off: %v", err)
			}
		})
	}
}

func TestDuplicateAvoidsAReservedAddress(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	moving, slug, _ := f.movedLater(t, "scheduled change")
	source, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "source-" + uuid.NewString()[:8], Lang: "en", Title: "Source"}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE entry_drafts SET slug = $2 WHERE entry_id = $1 AND slug = $3`, moving.ID, source.Slug+"-copy", slug); err != nil {
		t.Fatal(err)
	}
	copied, err := f.store.Duplicate(ctx, source.ID, f.editor)
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if copied.Slug != source.Slug+"-copy-2" {
		t.Fatalf("copy slug = %q, want %q", copied.Slug, source.Slug+"-copy-2")
	}
}
