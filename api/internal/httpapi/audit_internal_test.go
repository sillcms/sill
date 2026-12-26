package httpapi

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/audit"
)

func TestAuditCSVEndsWithPersonIDsAndProtectsText(t *testing.T) {
	actorID := uuid.MustParse("5ab9848d-ff10-4f5f-a40f-cd0c9a1c3684")
	impersonatorID := uuid.MustParse("7c19f2a4-4c8b-4f7e-9c11-7ef35c83f001")
	tokenID := uuid.MustParse("9f8e7d6c-5b4a-4c3d-8e2f-1a2b3c4d5e6f")
	body, err := auditCSV([]audit.Row{{
		Actor:        &audit.Person{ID: actorID, Name: "Ada"},
		Impersonator: &audit.Person{ID: impersonatorID, Name: "Admin"},
		Impersonated: true,
		TokenID:      &tokenID,
		TokenName:    "Writer bot",
		Via:          audit.ViaAPIToken,
		Action:       "entries.publish",
		ObjectKind:   "entry",
		ObjectID:     "entry-1",
		ObjectName:   "=HYPERLINK(1)",
		Changes:      2,
		CreatedAt:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "time,actor,impersonator,impersonated,via,token_id,token_name,action,object_kind,object_id,object_name,changes,actor_id,impersonator_id\n" +
		"2026-12-01T10:00:00Z,Ada,Admin,true,api_token,9f8e7d6c-5b4a-4c3d-8e2f-1a2b3c4d5e6f,Writer bot,entries.publish,entry,entry-1,'=HYPERLINK(1),2,5ab9848d-ff10-4f5f-a40f-cd0c9a1c3684,7c19f2a4-4c8b-4f7e-9c11-7ef35c83f001\n"
	if got := string(body); got != want {
		t.Fatalf("csv = %q, want %q", got, want)
	}
}
