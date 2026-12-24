package httpapi

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
)

func TestCanReceiveEventGatesDeployAndNotification(t *testing.T) {
	editor := &auth.User{ID: uuid.New(), Role: auth.RoleEditor}
	admin := &auth.User{ID: uuid.New(), Role: auth.RoleAdministrator}
	deploy := adminevents.Event{Type: adminevents.TypeJobChanged, Kind: adminevents.JobDeploy}
	if canReceiveEvent(&auth.User{ID: uuid.New(), Role: auth.RoleAuthor}, deploy) {
		t.Fatal("author received job.changed for a deploy it cannot read")
	}
	if !canReceiveEvent(editor, deploy) {
		t.Fatal("editor did not receive job.changed for a deploy it can read")
	}
	if !canReceiveEvent(admin, deploy) {
		t.Fatal("administrator did not receive job.changed for a deploy")
	}

	scoped := &auth.User{ID: uuid.New(), Role: auth.RoleAdministrator,
		Scopes: map[auth.Capability]bool{auth.CapEntriesRead: true}}
	notification := adminevents.Event{Type: adminevents.TypeNotification, UserID: &scoped.ID}
	if canReceiveEvent(scoped, notification) {
		t.Fatal("token without preferences:manage_own received a notification event")
	}
	scoped.Scopes[auth.CapPreferencesManageOwn] = true
	if !canReceiveEvent(scoped, notification) {
		t.Fatal("token with preferences:manage_own did not receive its notification event")
	}
}
