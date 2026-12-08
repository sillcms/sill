package content_test

import (
	"errors"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestScheduleRescheduleAndCancelDraftChange(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "schedule-draft")
	edit := in
	edit.Title = "Scheduled title"
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}

	first := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	scheduled, err := store.ScheduleDraft(t.Context(), live.ID, first, editor)
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}
	if scheduled.DraftPublishAt == nil || !scheduled.DraftPublishAt.Equal(first) || scheduled.DraftNeedsReview {
		t.Fatalf("scheduled draft fields = publish_at %v needs_review %v", scheduled.DraftPublishAt, scheduled.DraftNeedsReview)
	}
	if scheduled.Version != saved.Version+1 {
		t.Fatalf("schedule version = %d, want %d", scheduled.Version, saved.Version+1)
	}

	scheduledOnly := true
	list, err := store.ListAll(t.Context(), content.ListFilter{ScheduledChange: &scheduledOnly})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != live.ID || list[0].DraftPublishAt == nil {
		t.Fatalf("scheduled-change list = %+v, want only the scheduled entry", list)
	}
	scheduledOnly = false
	list, err = store.ListAll(t.Context(), content.ListFilter{ScheduledChange: &scheduledOnly})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e.ID == live.ID {
			t.Fatalf("unscheduled list contains the scheduled entry: %+v", e)
		}
	}

	second := first.Add(time.Hour)
	rescheduled, err := store.ScheduleDraft(t.Context(), live.ID, second, editor)
	if err != nil {
		t.Fatalf("reschedule: %v", err)
	}
	if rescheduled.DraftPublishAt == nil || !rescheduled.DraftPublishAt.Equal(second) || rescheduled.Version != scheduled.Version+1 {
		t.Fatalf("rescheduled draft = %+v, want publish_at %v at version %d", rescheduled, second, scheduled.Version+1)
	}

	cancelled, err := store.CancelScheduledDraft(t.Context(), live.ID, editor)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.DraftPublishAt != nil || cancelled.DraftNeedsReview || !cancelled.HasDraft || cancelled.Version != rescheduled.Version+1 {
		t.Fatalf("cancelled draft = %+v", cancelled)
	}
	if _, err := store.CancelScheduledDraft(t.Context(), live.ID, editor); !errors.Is(err, content.ErrNoScheduledChange) {
		t.Fatalf("second cancel error = %v, want ErrNoScheduledChange", err)
	}
}

func TestSavingScheduledDraftMarksNeedsReview(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "schedule-edit")
	edit := in
	edit.Title = "Scheduled title"
	if _, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version}); err != nil {
		t.Fatal(err)
	}
	scheduled, err := store.ScheduleDraft(t.Context(), live.ID, time.Now().Add(time.Hour), editor)
	if err != nil {
		t.Fatal(err)
	}

	edit.Title = "Edited after scheduling"
	after, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: scheduled.Version})
	if err != nil {
		t.Fatal(err)
	}
	if !after.DraftNeedsReview || after.DraftNeedsReviewReason == "" || after.DraftPublishAt == nil {
		t.Fatalf("edit after scheduling = %+v, want a scheduled change marked needs_review with a reason", after)
	}
}
