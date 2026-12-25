package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

// auditKeys are the actor fields only the admin may see.
var auditKeys = []string{"created_by", "updated_by", "published_by", "scheduled_by",
	"draft_updated_by", "draft_scheduled_by", "revision_count", "revision_note", "schedule_failure_reason", "author_name", "actor_type",
	"reviewer_id", "reviewer_name", "review_submitted_by", "can_decide_review", "can_withdraw_review"}

func TestEntryAuditOnAdminReadsOnly(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Dana Levi", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	note := "First pass"
	in := content.Input{Type: "post", Slug: termSlug("audit"), Lang: "en", Title: "Before"}
	e, err := store.Create(ctx, in, &editor)
	if err != nil {
		t.Fatal(err)
	}
	in.Title, in.RevisionNote = "After", &note
	if _, err := store.Update(ctx, e.ID, in, &editor); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatusAs(ctx, e.ID, "published", nil, &editor); err != nil {
		t.Fatal(err)
	}
	in.Title, in.RevisionNote = "Draft", nil
	if _, err := store.Save(ctx, e.ID, in, &editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	// An open review round with a reviewer gives the admin detail every review key.
	if _, err := store.SubmitForReview(ctx, e.ID, content.ReviewInput{ReviewerID: &editor.ID}, &editor); err != nil {
		t.Fatal(err)
	}

	type actor struct {
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
	}
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+e.ID.String(), token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("detail status = %d body %s", status, raw)
	}
	var detail struct {
		Data struct {
			CreatedBy      *actor  `json:"created_by"`
			UpdatedBy      *actor  `json:"updated_by"`
			PublishedBy    *actor  `json:"published_by"`
			DraftUpdatedBy *actor  `json:"draft_updated_by"`
			DraftUpdatedAt *string `json:"draft_updated_at"`
			RevisionCount  *int    `json:"revision_count"`
		}
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatal(err)
	}
	d := detail.Data
	for name, got := range map[string]*actor{"created_by": d.CreatedBy, "updated_by": d.UpdatedBy,
		"published_by": d.PublishedBy, "draft_updated_by": d.DraftUpdatedBy} {
		if got == nil || got.ID != editor.ID || got.Name != "Dana Levi" {
			t.Errorf("detail %s = %+v, want %s Dana Levi", name, got, editor.ID)
		}
	}
	if d.DraftUpdatedAt == nil {
		t.Error("detail draft_updated_at missing")
	}
	if d.RevisionCount == nil || *d.RevisionCount != 2 {
		t.Errorf("detail revision_count = %v, want 2", d.RevisionCount)
	}
	for _, key := range auditKeys[len(auditKeys)-5:] {
		if !strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("detail lacks %q: %s", key, raw)
		}
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+e.ID.String()+"/revisions", token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("revisions status = %d body %s", status, raw)
	}
	var revisions struct {
		Data []struct {
			AuthorName string `json:"author_name"`
			Note       string `json:"note"`
			ActorType  string `json:"actor_type"`
			CreatedAt  string `json:"created_at"`
		}
		Total *int `json:"total"`
	}
	if err := json.Unmarshal(raw, &revisions); err != nil {
		t.Fatal(err)
	}
	if revisions.Total == nil || *revisions.Total != 2 || len(revisions.Data) != 2 {
		t.Fatalf("revisions total/len = %v/%d, want 2/2: %s", revisions.Total, len(revisions.Data), raw)
	}
	last := revisions.Data[1]
	if last.AuthorName != "Dana Levi" || last.Note != note || last.ActorType != content.ActorPerson || last.CreatedAt == "" {
		t.Errorf("oldest revision = %+v, want Dana Levi's note %q by a person with a time", last, note)
	}

	// The live entry is public; its responses must not carry the audit keys.
	for _, path := range []string{
		"/api/public/v1/entries/post/en/" + e.Slug,
		"/api/public/v1/entries?type=post&limit=100&lang=en",
	} {
		status, raw := apiRequest(t, app, http.MethodGet, path, "", nil)
		if status != fiber.StatusOK || !strings.Contains(string(raw), e.ID.String()) {
			t.Fatalf("%s status = %d, body lacks the entry: %s", path, status, raw)
		}
		for _, key := range auditKeys {
			if strings.Contains(string(raw), `"`+key+`"`) {
				t.Errorf("%s returns %q: %s", path, key, raw)
			}
		}
	}
}
