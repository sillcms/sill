package content_test

import (
	"errors"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestScheduledStatusRejectsPastPublishAt(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), validInput("schedule-past", "en"), author)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	past := time.Now().Add(-time.Hour)
	_, err = store.SetStatus(t.Context(), entry.ID, "scheduled", &past)
	var verr content.ValidationError
	if !errors.As(err, &verr) || verr.Field != "publish_at" {
		t.Fatalf("scheduled with past publish_at err = %v, want publish_at validation error", err)
	}

	future := time.Now().Add(time.Hour)
	got, err := store.SetStatus(t.Context(), entry.ID, "scheduled", &future)
	if err != nil || got.Status != "scheduled" {
		t.Fatalf("scheduled with future publish_at = %q, %v", got.Status, err)
	}
}

func TestUpdateRejectsPastPublishAtForScheduledEntry(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), validInput("update-schedule-past", "en"), author)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err := store.SetStatus(t.Context(), entry.ID, "scheduled", &future); err != nil {
		t.Fatalf("schedule: %v", err)
	}

	in := validInput("update-schedule-past", "en")
	past := time.Now().Add(-time.Hour)
	in.PublishAt = &past
	_, err = store.Update(t.Context(), entry.ID, in, author)
	var verr content.ValidationError
	if !errors.As(err, &verr) || verr.Field != "publish_at" {
		t.Fatalf("update scheduled entry with past publish_at err = %v, want publish_at validation error", err)
	}
	got, err := store.Get(t.Context(), entry.ID)
	if err != nil || got.PublishAt == nil || !got.PublishAt.After(time.Now()) {
		t.Fatalf("publish_at after rejected update = %v, %v; want unchanged future time", got.PublishAt, err)
	}
}
