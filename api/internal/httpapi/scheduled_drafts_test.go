package httpapi

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestScheduledChangeAPI(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	e := publishedPage(t, app, editor, "schedule-api-"+uuid.NewString()[:8], "Live title")
	status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Scheduled title"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	saved := decodeData[content.Entry](t, raw)

	path := "/api/v1/admin/entries/" + e.ID.String() + "/draft/schedule"
	status, raw = apiRequest(t, app, http.MethodPost, path, editor, map[string]any{})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("schedule without publish_at: %d %s, want 422", status, raw)
	}
	first := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	status, raw = apiRequest(t, app, http.MethodPost, path, editor, map[string]any{"publish_at": first.Format(time.RFC3339)})
	if status != http.StatusOK {
		t.Fatalf("schedule: %d %s", status, raw)
	}
	scheduled := decodeData[content.Entry](t, raw)
	if scheduled.DraftPublishAt == nil || !scheduled.DraftPublishAt.Equal(first) || scheduled.Version != saved.Version+1 {
		t.Fatalf("scheduled response = %+v, want publish_at %v at version %d", scheduled, first, saved.Version+1)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?scheduled_change=true&q="+e.Slug, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("list scheduled changes: %d %s", status, raw)
	}
	list := decodeData[[]content.Entry](t, raw)
	if len(list) != 1 || list[0].ID != e.ID || list[0].DraftPublishAt == nil {
		t.Fatalf("scheduled-change list = %+v, want only the scheduled entry", list)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?scheduled_change=false&q="+e.Slug, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("list unscheduled entries: %d %s", status, raw)
	}
	for _, row := range decodeData[[]content.Entry](t, raw) {
		if row.ID == e.ID {
			t.Fatalf("unscheduled list contains the scheduled entry: %+v", row)
		}
	}

	second := first.Add(time.Hour)
	status, raw = apiRequest(t, app, http.MethodPost, path, editor, map[string]any{"publish_at": second.Format(time.RFC3339)})
	if status != http.StatusOK {
		t.Fatalf("reschedule: %d %s", status, raw)
	}
	if got := decodeData[content.Entry](t, raw); got.DraftPublishAt == nil || !got.DraftPublishAt.Equal(second) {
		t.Fatalf("rescheduled publish_at = %v, want %v", got.DraftPublishAt, second)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE entry_drafts SET needs_review = true, needs_review_reason = 'the entry changed after it was scheduled' WHERE entry_id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+e.ID.String(), editor, nil)
	if got := decodeData[content.Entry](t, raw); status != http.StatusOK || !got.DraftNeedsReview || got.DraftNeedsReviewReason == "" {
		t.Fatalf("admin read with conflict = %d %+v, want draft_needs_review with a reason", status, got)
	}

	status, raw = apiRequest(t, app, http.MethodDelete, path, editor, nil)
	if status != http.StatusOK {
		t.Fatalf("cancel: %d %s", status, raw)
	}
	cancelled := decodeData[content.Entry](t, raw)
	if cancelled.DraftPublishAt != nil || cancelled.DraftNeedsReview || !cancelled.HasDraft {
		t.Fatalf("cancelled response = %+v", cancelled)
	}
}

func TestScheduledChangeRoutesCheckCapabilities(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	author := tokenFor(t, pool, "author")
	contributor := tokenFor(t, pool, "contributor")
	e := publishedPage(t, app, editor, "schedule-caps-"+uuid.NewString()[:8], "Editor page")
	status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Pending"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	path := "/api/v1/admin/entries/" + e.ID.String() + "/draft/schedule"
	body := map[string]any{"publish_at": time.Now().Add(time.Hour).Format(time.RFC3339)}
	for _, tc := range []struct {
		name, token, method string
	}{
		{"author schedules another's draft", author, http.MethodPost},
		{"author cancels another's draft", author, http.MethodDelete},
		{"contributor schedules", contributor, http.MethodPost},
		{"contributor cancels", contributor, http.MethodDelete},
	} {
		if status, raw := apiRequest(t, app, tc.method, path, tc.token, body); status != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", tc.name, status, raw)
		}
	}
}
