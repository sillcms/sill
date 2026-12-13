package content_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestListPageShowsLastChange(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	omer := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'Dana Levi' WHERE id = $1`, dana.ID); err != nil {
		t.Fatal(err)
	}
	agent := &auth.User{ID: omer.ID, Role: auth.RoleEditor, Agent: "Claude"}
	note := func(s string) *string { return &s }

	last := func(id uuid.UUID) content.Entry {
		t.Helper()
		page, err := store.ListPage(ctx, content.ListFilter{})
		if err != nil {
			t.Fatalf("ListPage: %v", err)
		}
		for _, e := range page.Data {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("entry %s not listed", id)
		return content.Entry{}
	}
	in := content.Input{Type: "post", Slug: "spring-hours", Lang: "en", Title: "Spring hours", RevisionNote: note(" First draft ")}
	e, err := store.Create(ctx, in, dana)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := last(e.ID)
	if got.RevisionNote != "First draft" || got.UpdatedBy == nil || got.UpdatedBy.ID == nil ||
		*got.UpdatedBy.ID != dana.ID || got.UpdatedBy.Name != "Dana Levi" || got.UpdatedBy.Agent != "" {
		t.Fatalf("after create: note %q, by %+v", got.RevisionNote, got.UpdatedBy)
	}

	in.RevisionNote = note("Added Sunday hours")
	if _, err := store.Save(ctx, e.ID, in, agent, content.SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got = last(e.ID)
	if got.RevisionNote != "Added Sunday hours" || got.UpdatedBy == nil || got.UpdatedBy.Agent != "Claude" || *got.UpdatedBy.ID != omer.ID {
		t.Fatalf("after agent save: note %q, by %+v", got.RevisionNote, got.UpdatedBy)
	}

	in.RevisionNote = nil
	if _, err := store.Save(ctx, e.ID, in, dana, content.SaveOptions{Autosave: true}); err != nil {
		t.Fatalf("autosave: %v", err)
	}
	if got = last(e.ID); got.RevisionNote != "Added Sunday hours" || got.UpdatedBy.Agent != "" {
		t.Fatalf("autosave: note %q, by %+v; want the note kept and Dana without an agent", got.RevisionNote, got.UpdatedBy)
	}

	if _, err := store.SetStatusAs(ctx, e.ID, "published", nil, omer); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if got = last(e.ID); got.RevisionNote != "Added Sunday hours" || *got.UpdatedBy.ID != omer.ID {
		t.Fatalf("after publish: note %q, by %+v; want the note kept and Omer", got.RevisionNote, got.UpdatedBy)
	}

	// A published entry saves to its working draft; the list still shows the note.
	in.RevisionNote = note("Fixed photo captions")
	drafted, err := store.Save(ctx, e.ID, in, dana, content.SaveOptions{})
	if err != nil {
		t.Fatalf("draft save: %v", err)
	}
	if got = last(e.ID); got.RevisionNote != "Fixed photo captions" || *got.UpdatedBy.ID != dana.ID {
		t.Fatalf("after draft save: note %q, by %+v", got.RevisionNote, got.UpdatedBy)
	}

	if _, err := store.PublishDraft(ctx, e.ID, drafted.Version, agent); err != nil {
		t.Fatalf("publish draft: %v", err)
	}
	if got = last(e.ID); got.RevisionNote != "Fixed photo captions" || got.UpdatedBy == nil ||
		*got.UpdatedBy.ID != omer.ID || got.UpdatedBy.Agent != "Claude" {
		t.Fatalf("after draft publish: note %q, by %+v; want Dana's note and Omer through Claude", got.RevisionNote, got.UpdatedBy)
	}

	in.RevisionNote = nil
	if _, err := store.Save(ctx, e.ID, in, dana, content.SaveOptions{}); err != nil {
		t.Fatalf("save without note: %v", err)
	}
	if got = last(e.ID); got.RevisionNote != "" {
		t.Fatalf("save without a note kept %q", got.RevisionNote)
	}

	if _, err := store.SetStatus(ctx, e.ID, "draft"); err != nil {
		t.Fatalf("internal status change: %v", err)
	}
	if got = last(e.ID); got.UpdatedBy == nil || *got.UpdatedBy.ID != dana.ID {
		t.Fatalf("an internal change replaced the last editor: %+v", got.UpdatedBy)
	}

	raw, err := json.Marshal(last(e.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"revision_note"`) {
		t.Errorf("an empty note is sent: %s", raw)
	}

	in.RevisionNote = note(strings.Repeat("n", content.MaxRevisionNote+1))
	var v content.ValidationError
	if _, err := store.Save(ctx, e.ID, in, dana, content.SaveOptions{}); !errors.As(err, &v) || v.Field != "revision_note" {
		t.Errorf("long note = %v, want ValidationError on revision_note", err)
	}
}

func TestApplyScheduledDraftShowsSchedulerAsLastChange(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	omer := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, dana, "scheduled-last-change")
	note := "Fixed photo captions"
	in.RevisionNote = &note
	in.Title = "Scheduled correction"
	if _, err := store.Save(ctx, live.ID, in, dana, content.SaveOptions{IfVersion: live.Version}); err != nil {
		t.Fatalf("draft save: %v", err)
	}
	if _, err := store.ScheduleDraft(ctx, live.ID, time.Now().Add(time.Hour), omer); err != nil {
		t.Fatalf("schedule draft: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, live.ID); err != nil {
		t.Fatalf("make the draft due: %v", err)
	}
	if err := store.ApplyDueDraft(ctx, live.ID); err != nil {
		t.Fatalf("apply due draft: %v", err)
	}

	page, err := store.ListPage(ctx, content.ListFilter{})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	for _, got := range page.Data {
		if got.ID != live.ID {
			continue
		}
		if got.RevisionNote != note || got.UpdatedBy == nil || got.UpdatedBy.ID == nil || *got.UpdatedBy.ID != omer.ID {
			t.Fatalf("after scheduled apply: note %q, by %+v; want Dana's note and Omer", got.RevisionNote, got.UpdatedBy)
		}
		return
	}
	t.Fatalf("entry %s not listed", live.ID)
}
