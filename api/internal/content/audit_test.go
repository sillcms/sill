package content_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestAuditFieldsFollowTheWritesThatSetThem(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	omer := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'Dana Levi' WHERE id = $1`, dana.ID); err != nil {
		t.Fatal(err)
	}
	agent := &auth.User{ID: omer.ID, Role: auth.RoleEditor, Agent: "Claude"}

	audit := func(id uuid.UUID) content.Entry {
		t.Helper()
		e, err := store.GetForEdit(ctx, id)
		if err != nil {
			t.Fatalf("GetForEdit: %v", err)
		}
		if e, err = store.WithAudit(ctx, e); err != nil {
			t.Fatalf("WithAudit: %v", err)
		}
		return e
	}
	is := func(field string, got *content.UpdatedBy, want *auth.User, name string) {
		t.Helper()
		if want == nil {
			if got != nil {
				t.Errorf("%s = %+v, want nil", field, got)
			}
			return
		}
		if got == nil || got.ID == nil || *got.ID != want.ID || got.Name != name {
			t.Errorf("%s = %+v, want %s named %q", field, got, want.ID, name)
		}
	}
	count := func(e content.Entry, want int) {
		t.Helper()
		if e.RevisionCount == nil || *e.RevisionCount != want {
			t.Errorf("revision_count = %v, want %d", e.RevisionCount, want)
		}
	}

	in := validInput("audit-trail", "en")
	created, err := store.Create(ctx, in, dana)
	if err != nil {
		t.Fatal(err)
	}
	e := audit(created.ID)
	is("created_by after create", e.CreatedBy, dana, "Dana Levi")
	is("updated_by after create", e.UpdatedBy, dana, "Dana Levi")
	is("published_by after create", e.PublishedBy, nil, "")
	count(e, 0)

	note := "Tightened the intro"
	in.Title, in.RevisionNote = "Edited by an agent", &note
	if _, err := store.Update(ctx, created.ID, in, agent); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("created_by after update", e.CreatedBy, dana, "Dana Levi")
	is("updated_by after update", e.UpdatedBy, omer, "Test")
	if e.UpdatedBy != nil && e.UpdatedBy.Agent != "Claude" {
		t.Errorf("updated_by agent = %q, want Claude", e.UpdatedBy.Agent)
	}
	count(e, 1)

	if _, err := store.SetStatusAs(ctx, created.ID, "scheduled", new(time.Now().Add(time.Hour)), omer); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("scheduled_by after schedule", e.ScheduledBy, omer, "Test")
	is("published_by after schedule", e.PublishedBy, nil, "")

	if _, err := store.SetStatusAs(ctx, created.ID, "published", nil, dana); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("published_by after publish", e.PublishedBy, dana, "Dana Levi")
	is("scheduled_by once published", e.ScheduledBy, nil, "")
	is("draft_updated_by with no draft", e.DraftUpdatedBy, nil, "")

	in.Title, in.RevisionNote = "Draft edit", nil
	if _, err := store.Save(ctx, created.ID, in, omer, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("draft_updated_by after draft save", e.DraftUpdatedBy, omer, "Test")
	if e.DraftUpdatedAt == nil {
		t.Error("draft_updated_at is nil after a draft save")
	}
	is("published_by after draft save", e.PublishedBy, dana, "Dana Levi")

	if _, err := store.ScheduleDraft(ctx, created.ID, time.Now().Add(time.Hour), dana); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("draft_scheduled_by after draft schedule", e.DraftScheduledBy, dana, "Dana Levi")

	if _, err := store.PublishDraft(ctx, created.ID, e.Version, omer); err != nil {
		t.Fatal(err)
	}
	e = audit(created.ID)
	is("published_by after draft publish", e.PublishedBy, omer, "Test")
	is("draft_updated_by after draft publish", e.DraftUpdatedBy, nil, "")
	is("draft_scheduled_by after draft publish", e.DraftScheduledBy, nil, "")
	count(e, 3)
}

func TestApplyDueDraftRecordsSchedulerAsPublisher(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	omer := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, dana, "audit-due-draft")
	in.Title = "Scheduled correction"
	if _, err := store.Save(ctx, live.ID, in, dana, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleDraft(ctx, live.ID, time.Now().Add(time.Hour), omer); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyDueDraft(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	e, err := store.WithAudit(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	if e.PublishedBy == nil || *e.PublishedBy.ID != omer.ID {
		t.Fatalf("published_by = %+v, want the scheduler %s", e.PublishedBy, omer.ID)
	}
}

func TestRevisionCarriesNoteAndActorType(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	agent := &auth.User{ID: dana.ID, Role: auth.RoleEditor, Agent: "Claude"}
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'Dana Levi' WHERE id = $1`, dana.ID); err != nil {
		t.Fatal(err)
	}
	in := validInput("audit-revisions", "en")
	created, err := store.Create(ctx, in, dana)
	if err != nil {
		t.Fatal(err)
	}
	note := "Fixed the dates"
	in.Title, in.RevisionNote = "By the agent", &note
	if _, err := store.Update(ctx, created.ID, in, agent); err != nil {
		t.Fatal(err)
	}
	in.Title, in.RevisionNote = "By Dana", nil
	if _, err := store.Update(ctx, created.ID, in, dana); err != nil {
		t.Fatal(err)
	}

	list, err := store.ListRevisions(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ note, actor, name string }
	want := []row{{"", content.ActorPerson, "Dana Levi"}, {note, content.ActorAgent, "Dana Levi"}}
	if len(list) != len(want) {
		t.Fatalf("revisions = %d, want %d", len(list), len(want))
	}
	for i, r := range list {
		if got := (row{r.Note, r.ActorType, r.AuthorName}); got != want[i] {
			t.Errorf("revision %d = %+v, want %+v", i, got, want[i])
		}
	}
	full, err := store.GetRevision(ctx, created.ID, list[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.Note != note || full.ActorType != content.ActorAgent || full.AuthorName != "Dana Levi" {
		t.Errorf("GetRevision = note %q, actor %q, name %q", full.Note, full.ActorType, full.AuthorName)
	}
}

func TestRescheduleBySaveRecordsTheNewScheduler(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	alice := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	bob := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	in := validInput("audit-reschedule", "en")
	created, err := store.Create(ctx, in, alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatusAs(ctx, created.ID, "scheduled", new(time.Now().Add(time.Hour)), alice); err != nil {
		t.Fatal(err)
	}
	scheduledBy := func() uuid.UUID {
		t.Helper()
		var id *uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT scheduled_by FROM entries WHERE id = $1`, created.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id == nil {
			return uuid.Nil
		}
		return *id
	}

	in.Title = "Edited without moving the schedule"
	if _, err := store.Update(ctx, created.ID, in, bob); err != nil {
		t.Fatal(err)
	}
	if got := scheduledBy(); got != alice.ID {
		t.Errorf("scheduled_by after an edit that keeps publish_at = %s, want %s", got, alice.ID)
	}

	in.PublishAt = new(time.Now().Add(2 * time.Hour))
	if _, err := store.Update(ctx, created.ID, in, bob); err != nil {
		t.Fatal(err)
	}
	if got := scheduledBy(); got != bob.ID {
		t.Errorf("scheduled_by after a reschedule by save = %s, want %s", got, bob.ID)
	}
}

func TestApplyDueDraftKeepsTheSchedulingAgent(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	dana := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	agent := &auth.User{ID: dana.ID, Role: auth.RoleEditor, Agent: "Claude"}
	live, in := publishedEntry(t, store, dana, "audit-agent-draft")
	in.Title = "Agent correction"
	if _, err := store.Save(ctx, live.ID, in, dana, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleDraft(ctx, live.ID, time.Now().Add(time.Hour), agent); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyDueDraft(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	e, err := store.WithAudit(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	if e.UpdatedBy == nil || e.UpdatedBy.Agent != "Claude" {
		t.Errorf("updated_by = %+v, want agent Claude", e.UpdatedBy)
	}
	list, err := store.ListRevisions(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 || list[0].ActorType != content.ActorAgent {
		t.Fatalf("latest revision = %+v, want actor_type agent", list)
	}
}
